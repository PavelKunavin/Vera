package com.vera.feature.catalog.domain

/**
 * The kind of media a catalog entry can carry, matching the backend media
 * module's `kind`.
 */
enum class MediaKind(val wire: String) {
    /** A still image shown while browsing the catalog. */
    Poster("poster"),

    /** The playable video of the content. */
    Video("video");

    companion object {
        fun fromWire(value: String?): MediaKind? =
            entries.firstOrNull { it.wire == value }
    }
}

/**
 * A stored media asset as returned by an upload. It carries only metadata; the
 * bytes live on the backend and are addressed by [id].
 */
data class MediaAsset(
    val id: String,
    val kind: MediaKind,
    val contentId: String?,
    val originalFilename: String,
    val contentType: String,
    val sizeBytes: Long,
)

/**
 * A locally picked file, ready to be uploaded. It abstracts the platform file
 * picker so the upload path can be unit-tested on the JVM without content
 * resolvers or URIs: [openStream] supplies the bytes only when the upload
 * actually runs, so a large file is never materialised in memory.
 */
interface PickedMedia {
    /** The display name of the file (for example from the content resolver). */
    val displayName: String

    /** The exact size in bytes, or null when the provider cannot report it. */
    val sizeBytes: Long?

    /** The media type the provider declares, or null when unknown. */
    val declaredContentType: String?

    /**
     * Opens a fresh stream over the file's bytes. The caller closes it. It is
     * called once per upload attempt, so a retry reads the file again rather
     * than relying on a consumed stream.
     */
    fun openStream(): java.io.InputStream
}
