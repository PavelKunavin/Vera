package com.vera.feature.catalog.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.feature.catalog.domain.AdminCatalogRepository
import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.FilmStatus
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.MediaRepository
import com.vera.feature.catalog.domain.PickedMedia
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Owns the administrator's film-management state: the film list and the
 * create/edit form. All backend work runs in [viewModelScope].
 *
 * The backend enforces administrator rights server-side; this ViewModel does not
 * check the role itself, so a non-administrator who reached it (for example after
 * a role change) gets a clear [CatalogError.Forbidden] instead of a crash.
 *
 * When the repository reports a missing/rejected session
 * ([CatalogError.NoSession]/[CatalogError.Unauthorized]) it sets [sessionExpired]
 * so the host can return the user to the sign-in screen. The feature never clears
 * the token itself.
 */
class AdminCatalogViewModel(
    private val repository: AdminCatalogRepository,
    /** Uploads poster and video files; optional so existing call sites compile. */
    private val mediaRepository: MediaRepository? = null,
) : ViewModel() {

    private val _uiState = MutableStateFlow<AdminCatalogUiState>(AdminCatalogUiState.FilmList(isLoading = true))
    val uiState: StateFlow<AdminCatalogUiState> = _uiState.asStateFlow()

    private val _sessionExpired = MutableStateFlow(false)
    val sessionExpired: StateFlow<Boolean> = _sessionExpired.asStateFlow()

    private var listLoadInFlight = false

    /**
     * The running upload per kind, so a second pick or a cancel can stop the
     * previous one. A cancelled job interrupts the blocking upload, which the
     * data layer surfaces as a cancellation rather than a partial asset.
     */
    private val uploadJobs = mutableMapOf<MediaKind, Job>()

    /** Loads (or reloads) films, optionally filtered by [status]. */
    fun loadFilms(status: FilmStatus? = null) {
        if (listLoadInFlight) return
        listLoadInFlight = true
        _uiState.value = AdminCatalogUiState.FilmList(filter = status, isLoading = true)
        viewModelScope.launch {
            val result = try {
                repository.listFilms(status)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CatalogResult.Failure(CatalogError.Server)
            }
            listLoadInFlight = false
            when (result) {
                is CatalogResult.Success ->
                    _uiState.value = AdminCatalogUiState.FilmList(films = result.value, filter = status)

                is CatalogResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.value = AdminCatalogUiState.FilmList(filter = status, error = result.error)
                }
            }
        }
    }

    /** Opens the create-film form. */
    fun startCreate() {
        _uiState.value = AdminCatalogUiState.Editor()
    }

    /** Opens the edit form seeded from an existing film. */
    fun startEdit(film: AdminFilm) {
        _uiState.value = AdminCatalogUiState.Editor(filmId = film.id, form = FilmFormState.of(film))
        refreshFilm(film.id)
    }

    /**
     * Re-fetches one film from the backend and re-seeds the editor with the
     * authoritatively stored values (including the poster and video references).
     *
     * The form is first seeded synchronously from the passed-in film, so the card
     * opens instantly; this refetch then corrects it with the server's state, so a
     * card reopened from an out-of-date list still shows the media actually stored
     * for the film. It never clobbers the admin's in-progress work: the result is
     * applied only while the same film is still open and the admin has not picked
     * a new file, started an upload or submitted the form. A failed refetch leaves
     * the seeded form in place, which is preferable to blocking the edit.
     */
    private fun refreshFilm(filmId: String) {
        viewModelScope.launch {
            val result = try {
                repository.getFilm(filmId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CatalogResult.Failure(CatalogError.Server)
            }
            if (result is CatalogResult.Failure && isSessionError(result.error)) {
                markSessionExpired()
                return@launch
            }
            val fresh = (result as? CatalogResult.Success)?.value ?: return@launch
            _uiState.update { state ->
                val editor = state as? AdminCatalogUiState.Editor ?: return@update state
                if (editor.filmId != filmId) return@update state
                val form = editor.form
                val untouched = form.poster.file == null && form.video.file == null &&
                    !form.poster.isUploading && !form.video.isUploading && !form.isSubmitting
                if (!untouched) return@update state
                // Take only the authoritative media references; keep the admin's
                // other field edits exactly as they are.
                val freshForm = FilmFormState.of(fresh)
                editor.copy(form = form.copy(poster = freshForm.poster, video = freshForm.video))
            }
        }
    }

    /** Leaves the form without saving, back to the (reloaded) list. */
    fun cancelEditor() {
        listLoadInFlight = false
        loadFilms()
    }

    /** Applies a change to the current form, clearing any prior error. */
    fun updateForm(transform: (FilmFormState) -> FilmFormState) {
        _uiState.update { state ->
            val editor = state as? AdminCatalogUiState.Editor ?: return@update state
            editor.copy(form = transform(editor.form).copy(error = null))
        }
    }

    /**
     * Records an admin-chosen file for [kind] and starts uploading it straight
     * away: the form only stores the asset id the backend returns, so the upload
     * must complete before the film can be saved with that media. A new pick
     * cancels any upload already running for the same kind.
     *
     * An upload is only started when a media repository is configured; without
     * one (a build that has not wired media yet) the pick is kept so the form is
     * still usable for a manually entered reference.
     */
    fun pickMedia(kind: MediaKind, file: PickedMedia) {
        val repo = mediaRepository
        // Mark the slot as uploading straight away: the upload is launched below,
        // so the form must already report it as in progress (and block submit)
        // rather than showing an editable-but-about-to-change slot for a frame.
        val slot = MediaSlotState(file = file, isUploading = repo != null, totalBytes = file.sizeBytes)
        _uiState.update { state ->
            val editor = state as? AdminCatalogUiState.Editor ?: return@update state
            editor.copy(
                form = editor.form
                    .withSlot(kind, slot)
                    .copy(error = null),
            )
        }
        // Only start an upload when the pick actually landed in an open editor
        // (it does not when the form was closed meanwhile) and media is wired.
        if (repo == null || _uiState.value !is AdminCatalogUiState.Editor) return

        uploadJobs[kind]?.cancel()
        uploadJobs[kind] = viewModelScope.launch {
            runUpload(kind, file, repo)
        }
    }

    /** Clears [kind]'s slot: removes a chosen or already-uploaded asset. */
    fun clearMedia(kind: MediaKind) {
        uploadJobs[kind]?.cancel()
        uploadJobs.remove(kind)
        _uiState.update { state ->
            val editor = state as? AdminCatalogUiState.Editor ?: return@update state
            editor.copy(
                form = editor.form.withSlot(kind, MediaSlotState()).copy(error = null),
            )
        }
    }

    /** Cancels an in-flight upload for [kind], keeping the picked file. */
    fun cancelUpload(kind: MediaKind) {
        uploadJobs[kind]?.cancel()
        uploadJobs.remove(kind)
        _uiState.update { state ->
            val editor = state as? AdminCatalogUiState.Editor ?: return@update state
            val slot = editor.form.slot(kind).copy(isUploading = false)
            editor.copy(form = editor.form.withSlot(kind, slot))
        }
    }

    /** Retries a failed upload for [kind] with the same picked file. */
    fun retryUpload(kind: MediaKind) {
        val editor = _uiState.value as? AdminCatalogUiState.Editor ?: return
        val file = editor.form.slot(kind).file ?: return
        val repo = mediaRepository ?: return
        uploadJobs[kind]?.cancel()
        uploadJobs[kind] = viewModelScope.launch {
            runUpload(kind, file, repo)
        }
    }

    /**
     * Runs one upload for [kind], publishing progress and the result into the
     * slot. A cancelled job (a new pick, a clear or the screen leaving) leaves
     * the state alone: the cancellation handler simply returns so a newer slot is
     * not clobbered.
     */
    private suspend fun runUpload(kind: MediaKind, file: PickedMedia, repo: MediaRepository) {
        val contentId = (_uiState.value as? AdminCatalogUiState.Editor)?.filmId
        // Editing an existing film: uploading the same kind again replaces the
        // stored asset. Creating a new film has no content id yet; the asset is
        // uploaded unbound and referenced by the film on save.
        val replace = contentId != null

        setSlot(kind) { it.copy(isUploading = true, bytesUploaded = 0, totalBytes = file.sizeBytes, error = null) }

        val result = try {
            repo.upload(
                kind = kind,
                file = file,
                contentId = contentId,
                replace = replace,
                onProgress = { written, total ->
                    setSlot(kind) { it.copy(bytesUploaded = written, totalBytes = total ?: it.totalBytes) }
                },
            )
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            CatalogResult.Failure(CatalogError.Server)
        }

        when (result) {
            is CatalogResult.Success -> {
                uploadJobs.remove(kind)
                setSlot(kind) { it.copy(isUploading = false, asset = result.value, error = null) }
            }

            is CatalogResult.Failure -> {
                if (isSessionError(result.error)) {
                    markSessionExpired()
                    return
                }
                uploadJobs.remove(kind)
                setSlot(kind) { it.copy(isUploading = false, error = result.error) }
            }
        }
    }

    private fun setSlot(kind: MediaKind, transform: (MediaSlotState) -> MediaSlotState) {
        _uiState.update { state ->
            val editor = state as? AdminCatalogUiState.Editor ?: return@update state
            editor.copy(form = editor.form.withSlot(kind, editor.form.slot(kind).let(transform)))
        }
    }

    private fun FilmFormState.slot(kind: MediaKind): MediaSlotState =
        if (kind == MediaKind.Poster) poster else video

    private fun FilmFormState.withSlot(kind: MediaKind, slot: MediaSlotState): FilmFormState =
        if (kind == MediaKind.Poster) copy(poster = slot) else copy(video = slot)

    /**
     * Submits the current form: creates a film when editing nothing, otherwise
     * replaces the existing film's fields. On success it returns to the list; a
     * second call while a request is in flight is ignored.
     */
    fun submitForm() {
        val editor = _uiState.value as? AdminCatalogUiState.Editor ?: return
        if (!editor.form.canSubmit) return

        val filmId = editor.filmId
        val draft = editor.form.toDraft()
        _uiState.update { state ->
            val ed = state as? AdminCatalogUiState.Editor ?: return@update state
            ed.copy(form = ed.form.copy(isSubmitting = true, error = null))
        }
        viewModelScope.launch {
            val result = try {
                if (filmId == null) repository.createFilm(draft) else repository.editFilm(filmId, draft)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CatalogResult.Failure(CatalogError.Server)
            }
            when (result) {
                is CatalogResult.Success -> {
                    listLoadInFlight = false
                    loadFilms()
                }

                is CatalogResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { state ->
                        val ed = state as? AdminCatalogUiState.Editor ?: return@update state
                        ed.copy(form = ed.form.copy(isSubmitting = false, error = result.error))
                    }
                }
            }
        }
    }

    /** Publishes or hides a film, reloading the list on success. */
    fun setPublished(film: AdminFilm, publish: Boolean) {
        viewModelScope.launch {
            val result = try {
                if (publish) repository.publishFilm(film.id) else repository.unpublishFilm(film.id)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CatalogResult.Failure(CatalogError.Server)
            }
            when (result) {
                is CatalogResult.Success -> {
                    listLoadInFlight = false
                    loadFilms(currentFilter())
                }

                is CatalogResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    // A failed publish/hide must not masquerade as a load
                    // failure: keep the current list and surface the action's
                    // error separately, above it.
                    _uiState.value = AdminCatalogUiState.FilmList(
                        films = currentFilms(),
                        filter = currentFilter(),
                        actionError = result.error,
                    )
                }
            }
        }
    }

    private fun currentFilms(): List<AdminFilm> =
        (_uiState.value as? AdminCatalogUiState.FilmList)?.films.orEmpty()

    private fun currentFilter(): FilmStatus? =
        (_uiState.value as? AdminCatalogUiState.FilmList)?.filter

    private fun isSessionError(error: CatalogError): Boolean =
        error == CatalogError.NoSession || error == CatalogError.Unauthorized

    private fun markSessionExpired() {
        _sessionExpired.value = true
    }
}
