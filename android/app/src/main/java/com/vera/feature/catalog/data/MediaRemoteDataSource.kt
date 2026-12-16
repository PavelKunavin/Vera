package com.vera.feature.catalog.data

import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.PickedMedia

/**
 * The remote media operation the repository needs. It is an interface so the
 * repository's token handling, content-type resolution and error mapping can be
 * unit-tested on the JVM with a fake, without HTTP. The concrete implementation
 * lives in [HttpMediaRemoteDataSource]. The call carries the bearer token the
 * repository supplies; uploading is administrator-only on the backend.
 *
 * [onProgress] is invoked as bytes are written, so the presentation layer can
 * show a determinate progress bar; it is called on the calling (background)
 * thread as the blocking upload runs. The bytes are streamed from [file], so the
 * whole asset is never held in memory.
 */
interface MediaRemoteDataSource {

    /** POST /admin/catalog/media, streaming [file] as the request body. */
    fun upload(
        token: String,
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        contentType: String,
        onProgress: (bytesWritten: Long, total: Long?) -> Unit,
    ): MediaAsset
}
