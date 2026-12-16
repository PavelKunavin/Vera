package com.vera.feature.cinemaroom.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.CinemaRoomRepository
import com.vera.feature.cinemaroom.domain.CinemaRoomResult
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import com.vera.feature.cinemaroom.domain.RoomSelection
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Owns the cinema room feature state and exposes it as a [StateFlow]. All backend
 * work runs in [viewModelScope], so requests are cancelled automatically when the
 * ViewModel is cleared.
 *
 * It depends only on the [CinemaRoomRepository] abstraction, which makes the full
 * state machine unit-testable on the JVM without Android or a network.
 *
 * When the repository reports that the session is missing or rejected
 * ([CinemaRoomError.NoSession]/[CinemaRoomError.Unauthorized]), it sets
 * [sessionExpired] so the host can return the user to the sign-in screen. The
 * feature never clears the token itself: that remains the auth feature's concern.
 *
 * While a room is open, [openRoom] collects the room's realtime signals: a
 * selection change is applied only when its version is newer than the one already
 * held, and a (re)connection triggers a re-fetch of the room, so a change made
 * while the client was disconnected is never missed and a delayed event can never
 * overwrite a newer state.
 */
class CinemaRoomViewModel(
    private val repository: CinemaRoomRepository,
    /**
     * Resolves the selected film's title from the public catalog, so the room
     * shows a human title instead of the opaque content id. Optional: a build
     * without the catalog wired compiles and simply keeps showing the id.
     */
    private val catalogRepository: com.vera.feature.catalog.domain.CatalogRepository? = null,
) : ViewModel() {

    private val _uiState = MutableStateFlow<CinemaRoomUiState>(CinemaRoomUiState.RoomList(isLoading = true))
    val uiState: StateFlow<CinemaRoomUiState> = _uiState.asStateFlow()

    private val _sessionExpired = MutableStateFlow(false)
    val sessionExpired: StateFlow<Boolean> = _sessionExpired.asStateFlow()

    /** Guards against overlapping list loads (a stray second retry tap). */
    private var listLoadInFlight = false

    /** The realtime collection of the currently open room, cancelled when it closes. */
    private var roomSignalsJob: Job? = null

    /** Loads (or reloads) the rooms of the signed-in account. Used at start and on retry. */
    fun loadRooms() {
        if (listLoadInFlight) return
        listLoadInFlight = true
        stopRoomSignals()
        _uiState.value = CinemaRoomUiState.RoomList(isLoading = true)
        viewModelScope.launch {
            when (val result = repository.listRooms()) {
                is CinemaRoomResult.Success -> {
                    listLoadInFlight = false
                    _uiState.value = CinemaRoomUiState.RoomList(rooms = result.value)
                }

                is CinemaRoomResult.Failure -> handleListFailure(result.error)
            }
        }
    }

    /** Opens the create-room form. */
    fun startCreate() {
        stopRoomSignals()
        _uiState.value = CinemaRoomUiState.Creating()
    }

    /** Leaves the create-room form without creating anything, back to the list. */
    fun cancelCreate() {
        listLoadInFlight = false
        loadRooms()
    }

    fun onNameChanged(name: String) {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.Creating) state.copy(name = name, error = null) else state
        }
    }

    /**
     * Creates a room from the current form. A second call while a request is in
     * flight is ignored, so the form cannot be submitted twice. On success the new
     * room is opened directly.
     */
    fun submitCreate(currentUserId: String = "") {
        val current = _uiState.value as? CinemaRoomUiState.Creating ?: return
        if (!current.canSubmit) return

        val name = current.name
        _uiState.value = current.copy(isSubmitting = true, error = null)
        viewModelScope.launch {
            val result = try {
                repository.createRoom(name)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CinemaRoomResult.Failure(CinemaRoomError.Server)
            }
            when (result) {
                is CinemaRoomResult.Success -> openRoom(result.value.id, currentUserId)
                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.value = current.copy(isSubmitting = false, error = result.error)
                }
            }
        }
    }

    /**
     * Loads a room and its members, then subscribes to its realtime signals for as
     * long as it stays open.
     */
    fun openRoom(roomId: String, currentUserId: String = "") {
        stopRoomSignals()
        _uiState.value = CinemaRoomUiState.RoomDetailsState(
            roomId = roomId,
            isLoading = true,
            currentUserId = currentUserId,
        )
        viewModelScope.launch {
            when (val result = repository.getRoom(roomId)) {
                is CinemaRoomResult.Success -> {
                    _uiState.value = CinemaRoomUiState.RoomDetailsState(
                        roomId = roomId,
                        details = result.value,
                        selection = result.value.selection,
                        currentUserId = currentUserId,
                    )
                    resolveSelectionTitle(result.value.selection.contentId)
                    collectRoomSignals(roomId, currentUserId)
                }

                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.value = CinemaRoomUiState.RoomDetailsState(
                        roomId = roomId,
                        error = result.error,
                        currentUserId = currentUserId,
                    )
                }
            }
        }
    }

    /** Re-fetches the currently open room from the backend without leaving it. */
    fun refreshRoom() {
        val current = _uiState.value as? CinemaRoomUiState.RoomDetailsState ?: return
        viewModelScope.launch {
            when (val result = repository.getRoom(current.roomId)) {
                is CinemaRoomResult.Success -> {
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState && state.roomId == current.roomId) {
                            state.copy(
                                details = result.value,
                                isLoading = false,
                                error = null,
                                selection = if (result.value.selection.version >= state.selection.version) {
                                    result.value.selection
                                } else {
                                    state.selection
                                },
                            )
                        } else {
                            state
                        }
                    }
                    resolveSelectionTitle(result.value.selection.contentId)
                }

                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) markSessionExpired()
                }
            }
        }
    }

    /** Returns from a room or the create form to the room list, reloading it. */
    fun backToList() {
        listLoadInFlight = false
        loadRooms()
    }

    /** Opens the catalog picker over the current room (owner only). */
    fun startPicking() {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.RoomDetailsState && state.canSelect) {
                state.copy(isPicking = true, selectionError = null)
            } else {
                state
            }
        }
    }

    /** Closes the catalog picker without changing the selection. */
    fun cancelPicking() {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.RoomDetailsState) state.copy(isPicking = false) else state
        }
    }

    /**
     * Applies the owner's choice (or clears it when [contentId] is null) to the
     * open room. The backend enforces ownership and freezes the selection while a
     * session is in progress. On success the local selection is advanced to the
     * returned version.
     */
    fun selectContent(contentId: String?) {
        val current = _uiState.value as? CinemaRoomUiState.RoomDetailsState ?: return
        if (!current.canSelect || current.isSettingSelection) return

        _uiState.value = current.copy(isPicking = false, isSettingSelection = true, selectionError = null)
        viewModelScope.launch {
            val result = try {
                repository.setSelection(current.roomId, contentId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CinemaRoomResult.Failure(CinemaRoomError.Server)
            }
            when (result) {
                is CinemaRoomResult.Success -> applySelection(result.value)
                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState) {
                            state.copy(isSettingSelection = false, selectionError = result.error)
                        } else {
                            state
                        }
                    }
                }
            }
        }
    }

    /**
     * Opens the film-manager picker over the current room. Only the owner sees
     * the affordance; a film manager or member never reaches here.
     */
    fun startPickingFilmManager() {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.RoomDetailsState && state.canManageFilmManager) {
                state.copy(isPickingFilmManager = true, filmManagerError = null)
            } else {
                state
            }
        }
    }

    /** Closes the film-manager picker without changing anything. */
    fun cancelPickingFilmManager() {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.RoomDetailsState) state.copy(isPickingFilmManager = false) else state
        }
    }

    /**
     * Delegates the room's film-manager role to [accountId]. The backend enforces
     * that only the owner may do this and that the target is an assignable member.
     * On success the room is refreshed so the member list and role labels reflect
     * the new delegation.
     */
    fun assignFilmManager(accountId: String) {
        val current = _uiState.value as? CinemaRoomUiState.RoomDetailsState ?: return
        if (!current.canManageFilmManager || current.isManagingFilmManager) return

        _uiState.value = current.copy(
            isPickingFilmManager = false,
            isManagingFilmManager = true,
            filmManagerError = null,
        )
        viewModelScope.launch {
            val result = try {
                repository.setFilmManager(current.roomId, accountId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CinemaRoomResult.Failure(CinemaRoomError.Server)
            }
            when (result) {
                is CinemaRoomResult.Success -> {
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState) {
                            state.copy(isManagingFilmManager = false, filmManagerError = null)
                        } else {
                            state
                        }
                    }
                    // The affected member's role changed; re-read the room so the
                    // member list and the owner's controls match the backend.
                    refreshRoom()
                }

                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState) {
                            state.copy(isManagingFilmManager = false, filmManagerError = result.error)
                        } else {
                            state
                        }
                    }
                }
            }
        }
    }

    /**
     * Returns the current film manager to a regular member. Owner-only, enforced
     * by the backend. On success the room is refreshed.
     */
    fun revokeFilmManager(accountId: String) {
        val current = _uiState.value as? CinemaRoomUiState.RoomDetailsState ?: return
        if (!current.canManageFilmManager || current.isManagingFilmManager) return

        _uiState.value = current.copy(isManagingFilmManager = true, filmManagerError = null)
        viewModelScope.launch {
            val result = try {
                repository.revokeFilmManager(current.roomId, accountId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CinemaRoomResult.Failure(CinemaRoomError.Server)
            }
            when (result) {
                is CinemaRoomResult.Success -> {
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState) {
                            state.copy(isManagingFilmManager = false, filmManagerError = null)
                        } else {
                            state
                        }
                    }
                    refreshRoom()
                }

                is CinemaRoomResult.Failure -> {
                    if (isSessionError(result.error)) {
                        markSessionExpired()
                        return@launch
                    }
                    _uiState.update { state ->
                        if (state is CinemaRoomUiState.RoomDetailsState) {
                            state.copy(isManagingFilmManager = false, filmManagerError = result.error)
                        } else {
                            state
                        }
                    }
                }
            }
        }
    }

    override fun onCleared() {
        stopRoomSignals()
        super.onCleared()
    }
    private fun collectRoomSignals(roomId: String, currentUserId: String) {
        roomSignalsJob = viewModelScope.launch {
            repository.roomSignals(roomId).collect { signal ->
                when (signal) {
                    is RoomRealtimeSignal.Connected -> {
                        // A (re)connection may have missed changes; re-fetch the
                        // authoritative state instead of trusting the stream alone.
                        refreshRoom()
                    }

                    is RoomRealtimeSignal.Selection -> {
                        _uiState.update { state ->
                            if (state is CinemaRoomUiState.RoomDetailsState &&
                                state.roomId == roomId &&
                                signal.update.version > state.selection.version
                            ) {
                                state.copy(
                                    selection = RoomSelection(
                                        contentId = signal.update.contentId,
                                        version = signal.update.version,
                                        selectedAt = signal.update.selectedAt,
                                    ),
                                )
                            } else {
                                state
                            }
                        }
                        resolveSelectionTitle(signal.update.contentId)
                    }
                }
            }
        }
    }

    private fun applySelection(selection: RoomSelection) {
        _uiState.update { state ->
            if (state is CinemaRoomUiState.RoomDetailsState) {
                state.copy(
                    selection = if (selection.version >= state.selection.version) selection else state.selection,
                    isSettingSelection = false,
                    // A successful change clears any stale error from a previous
                    // attempt, so a resolved problem never lingers on screen.
                    selectionError = null,
                )
            } else {
                state
            }
        }
        resolveSelectionTitle(selection.contentId)
    }

    /**
     * Resolves the selected film's title from the public catalog, so the room
     * shows a human title instead of the opaque content id. It is best-effort
     * and last-write-wins per content id: a failure leaves any previously shown
     * title in place, and a resolved title is only applied while the room still
     * has that content selected, so a stale lookup cannot overwrite a newer
     * selection. A null id (selection cleared) clears the title.
     */
    private fun resolveSelectionTitle(contentId: String?) {
        if (contentId == null) {
            _uiState.update { state ->
                if (state is CinemaRoomUiState.RoomDetailsState) state.copy(selectionTitle = null) else state
            }
            return
        }
        val catalog = catalogRepository ?: return
        viewModelScope.launch {
            val result = try {
                catalog.getContent(contentId)
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                null
            }
            if (result is com.vera.feature.catalog.domain.CatalogResult.Success) {
                val title = result.value.title
                _uiState.update { state ->
                    if (state is CinemaRoomUiState.RoomDetailsState && state.selection.contentId == contentId) {
                        state.copy(selectionTitle = title)
                    } else {
                        state
                    }
                }
            }
        }
    }

    private fun stopRoomSignals() {
        roomSignalsJob?.cancel()
        roomSignalsJob = null
    }

    private fun handleListFailure(error: CinemaRoomError) {
        listLoadInFlight = false
        if (isSessionError(error)) {
            markSessionExpired()
            return
        }
        _uiState.value = CinemaRoomUiState.RoomList(error = error)
    }

    private fun isSessionError(error: CinemaRoomError): Boolean =
        error == CinemaRoomError.NoSession || error == CinemaRoomError.Unauthorized

    private fun markSessionExpired() {
        _sessionExpired.value = true
    }
}
