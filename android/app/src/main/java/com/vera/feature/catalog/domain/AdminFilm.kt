package com.vera.feature.catalog.domain

/** Publication status of a catalog entry, as managed by an administrator. */
enum class FilmStatus(val wire: String) {
    /** Visible in the public catalog. */
    Available("available"),

    /** Unpublished; never returned by the public read API. */
    Hidden("hidden"),

    /** An unrecognised status; the UI must not assume it is published. */
    Unknown("");

    companion object {
        fun fromWire(value: String?): FilmStatus =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/**
 * A film as seen by an administrator: the public metadata plus the video-source
 * reference and the licence-terms binding, which are never part of the public
 * catalog. [videoSource] is a *reference* to where the media lives, never a
 * playable URL.
 */
data class AdminFilm(
    val id: String,
    val title: String,
    val description: String,
    val poster: String?,
    val releaseYear: Int?,
    val durationMs: Long?,
    val status: FilmStatus,
    val videoSource: String?,
    val licenseTermsVersionId: String?,
)

/** The editable fields of a film, used when creating or editing one. */
data class FilmDraft(
    val title: String = "",
    val description: String = "",
    val poster: String? = null,
    val releaseYear: Int? = null,
    val durationMs: Long? = null,
    val videoSource: String? = null,
    val licenseTermsVersionId: String? = null,
)
