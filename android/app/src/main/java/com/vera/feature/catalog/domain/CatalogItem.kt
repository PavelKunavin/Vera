package com.vera.feature.catalog.domain

/**
 * The kind of a catalog entry, as defined by the backend `catalog` module.
 * [Unknown] exists only so an unrecognised future type does not crash parsing.
 */
enum class ContentType(val wire: String) {
    Movie("movie"),
    Series("series"),
    Unknown("");

    companion object {
        fun fromWire(value: String?): ContentType =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }
}

/**
 * A published catalog entry as seen by an ordinary user browsing the catalog.
 *
 * It carries only what the public read API returns: no video source and no
 * licence binding (those are administrative concerns). [durationMs] is present
 * only for a film with a known length.
 */
data class CatalogItem(
    val id: String,
    val type: ContentType,
    val title: String,
    val description: String,
    val poster: String?,
    val releaseYear: Int?,
    val durationMs: Long?,
) {
    /**
     * True when the entry can be selected for a viewing session: the backend
     * admits only content with a known positive duration, which for this stage
     * is a film with a recorded length.
     */
    val isPlayable: Boolean
        get() = type == ContentType.Movie && durationMs != null && durationMs > 0
}
