package com.vera.feature.catalog.presentation

import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus
import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.PickedMedia

/**
 * The upload state of one media slot (poster or video) in the film form. A slot
 * is independent of the other, so a poster upload and a video upload can each
 * show their own progress and error.
 */
data class MediaSlotState(
    /** The admin-chosen local file, or null when nothing is chosen yet. */
    val file: PickedMedia? = null,

    /** The asset id the backend returned for the uploaded file, or null. */
    val asset: MediaAsset? = null,

    /** True while an upload is running. */
    val isUploading: Boolean = false,

    /** Bytes uploaded so far. */
    val bytesUploaded: Long = 0,

    /** The total size in bytes, when the provider reported it. */
    val totalBytes: Long? = null,

    /** A failed upload's error, cleared on retry or a new selection. */
    val error: CatalogError? = null,
) {
    /** A determinate progress in 0f..1f when the total is known, else null. */
    val progress: Float?
        get() {
            val total = totalBytes ?: return null
            if (total <= 0) return null
            return (bytesUploaded.toFloat() / total.toFloat()).coerceIn(0f, 1f)
        }

    /** True once the slot has a value to store on the film (uploaded or existing). */
    val hasValue: Boolean get() = asset != null

    /** The id to persist: a freshly uploaded asset, or the existing one. */
    val assetId: String? get() = asset?.id
}

/** The editable fields of a film plus the validation state of the form. */
data class FilmFormState(
    val title: String = "",
    val description: String = "",
    val releaseYear: String = "",
    val durationMinutes: String = "",
    val licenseTermsVersionId: String = "",
    val isSubmitting: Boolean = false,
    val error: CatalogError? = null,
    val poster: MediaSlotState = MediaSlotState(),
    val video: MediaSlotState = MediaSlotState(),
) {
    /** A title is required; the backend also enforces its length and other rules. */
    val canSubmit: Boolean
        get() = title.isNotBlank() && !isSubmitting && !poster.isUploading && !video.isUploading

    /**
     * Builds a draft from the form, converting the minute/space-separated inputs
     * to the wire units (duration in milliseconds). Invalid numbers become null,
     * so a partially-filled form is not blocked by a field the user has not
     * decided on; the backend still validates what is sent.
     *
     * The poster and video references are the uploaded asset ids: the admin form
     * uploads the files and stores the returned ids, so the film carries real
     * media links rather than manually typed references.
     */
    fun toDraft(): FilmDraft = FilmDraft(
        title = title.trim(),
        description = description.trim(),
        poster = poster.assetId,
        releaseYear = releaseYear.trim().toIntOrNull(),
        durationMs = durationMinutes.trim().toLongOrNull()?.takeIf { it > 0 }?.times(60_000L),
        videoSource = video.assetId,
        licenseTermsVersionId = licenseTermsVersionId.trim().ifBlank { null },
    )

    companion object {
        /**
         * Seeds the form from an existing film, for editing. Existing media is
         * represented as an already-uploaded slot (its id is kept and only
         * replaced when the admin picks and uploads a new file).
         */
        fun of(film: AdminFilm): FilmFormState = FilmFormState(
            title = film.title,
            description = film.description,
            releaseYear = film.releaseYear?.toString().orEmpty(),
            durationMinutes = film.durationMs?.let { (it / 60_000L).toString() }.orEmpty(),
            licenseTermsVersionId = film.licenseTermsVersionId.orEmpty(),
            poster = existingSlot(film.poster, MediaKind.Poster),
            video = existingSlot(film.videoSource, MediaKind.Video),
        )

        /**
         * Builds a slot that already carries a stored asset id (from an existing
         * film). The asset's descriptive fields are unknown here, so only the id
         * and kind are kept; the value is preserved when the form is saved.
         */
        private fun existingSlot(assetId: String?, kind: MediaKind): MediaSlotState =
            if (assetId.isNullOrBlank()) {
                MediaSlotState()
            } else {
                MediaSlotState(
                    asset = MediaAsset(
                        id = assetId,
                        kind = kind,
                        contentId = null,
                        originalFilename = "",
                        contentType = "",
                        sizeBytes = 0,
                    ),
                )
            }
    }
}

/**
 * The state that drives the administrator's film-management section: either the
 * film list, or the create/edit form.
 */
sealed interface AdminCatalogUiState {

    /** The film list, with an optional status filter. */
    data class FilmList(
        val films: List<AdminFilm> = emptyList(),
        val filter: FilmStatus? = null,
        val isLoading: Boolean = false,
        /**
         * A failure that prevented the list from loading. It replaces the list
         * with an error screen, so it is only set by [loadFilms].
         */
        val error: CatalogError? = null,
        /**
         * The result of a publish/hide action on one film. It is kept separate
         * from [error] so a failed action never hides the (still valid) list
         * behind a "could not load films" screen; the list stays visible and the
         * action's failure is shown above it.
         */
        val actionError: CatalogError? = null,
    ) : AdminCatalogUiState {
        /** True once a successful load produced an empty list. */
        val isEmpty: Boolean get() = !isLoading && error == null && films.isEmpty()
    }

    /** The create/edit form. [filmId] is null when creating a new film. */
    data class Editor(
        val filmId: String? = null,
        val form: FilmFormState = FilmFormState(),
    ) : AdminCatalogUiState
}
