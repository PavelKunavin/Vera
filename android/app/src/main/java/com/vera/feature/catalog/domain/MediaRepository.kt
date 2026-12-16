package com.vera.feature.catalog.domain

/**
 * The media contract used by the administrator's film form: uploading a poster
 * or a video file and binding it to a catalog entry. Implementations live in the
 * data layer and own token persistence and HTTP.
 *
 * Uploads are administrator-only on the backend; the data layer supplies the
 * bearer token. The bytes are streamed from the picked file, so a large video is
 * never loaded into memory. [onProgress] reports bytes written so the UI can
 * show a determinate progress bar; it is called on a background thread as the
 * upload runs.
 */
interface MediaRepository {

    /**
     * Uploads [file] as an asset of [kind] for [contentId]. When [replace] is
     * true, an existing asset of the same kind for the content is replaced
     * instead of refused with a conflict.
     */
    suspend fun upload(
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        onProgress: (bytesWritten: Long, total: Long?) -> Unit = { _, _ -> },
    ): CatalogResult<MediaAsset>
}
