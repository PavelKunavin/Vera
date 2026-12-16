package com.vera.feature.catalog.data

import com.google.gson.Gson
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.bodyText
import com.vera.core.network.dto.MediaAssetDto
import com.vera.core.network.toApiException
import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.PickedMedia
import java.io.IOException
import okhttp3.MediaType.Companion.toMediaTypeOrNull
import okhttp3.RequestBody
import okio.BufferedSink
import okio.source

/**
 * Uploads and downloads media through the shared [HttpClient].
 *
 * The upload body is a streaming [RequestBody]: the picked file's bytes are
 * copied to the socket as they are read, so a large film is never held in
 * memory. Progress is reported through [onProgress] as bytes are written, which
 * the presentation layer turns into a determinate progress bar. A cancelled
 * coroutine interrupts the blocking write, which surfaces as an [IOException]
 * and stops the upload.
 */
class HttpMediaRemoteDataSource(
    private val http: HttpClient,
    private val gson: Gson,
) : MediaRemoteDataSource {

    /**
     * Uploads [file] as an asset of [kind], optionally bound to [contentId].
     * [replace] lets a second upload of the same content+kind take the place of
     * the existing one. [onProgress] is called with the bytes written and the
     * total (which is null when the provider did not report a size).
     *
     * The metadata travels in the query string and the filename header, exactly
     * as the backend media adapter expects; the body is the raw file bytes.
     */
    override fun upload(
        token: String,
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        contentType: String,
        onProgress: (bytesWritten: Long, total: Long?) -> Unit,
    ): MediaAsset {
        val path = buildString {
            append("/admin/catalog/media?kind=")
            append(kind.wire)
            if (contentId != null && contentId.isNotBlank()) {
                append("&contentId=")
                append(contentId)
            }
            if (replace) {
                append("&replace=true")
            }
        }

        val body = ProgressRequestBody(
            file = file,
            contentType = contentType,
            onProgress = onProgress,
        )

        val request = http.newBodyRequest(
            path = path,
            method = "POST",
            contentType = contentType,
            body = body,
            bearerToken = token,
            headers = mapOf("X-Vera-Filename" to file.displayName),
        )

        val response = try {
            http.execute(request)
        } catch (io: IOException) {
            throw ApiException.Network(io.message ?: "upload failed", io)
        }
        return response.use {
            val text = it.bodyText()
            if (!it.isSuccessful) {
                throw it.toApiException(gson, text)
            }
            val dto = gson.fromJson(text, MediaAssetDto::class.java)
                ?: throw ApiException.Server(null, "empty upload response")
            dto.toDomain()
        }
    }

    private fun MediaAssetDto.toDomain(): MediaAsset {
        val parsedKind = MediaKind.fromWire(kind)
            ?: throw ApiException.Server(null, "unknown media kind in response")
        return MediaAsset(
            id = id,
            kind = parsedKind,
            contentId = contentId,
            originalFilename = originalFilename,
            contentType = contentType,
            sizeBytes = sizeBytes,
        )
    }
}

/**
 * A [RequestBody] over a [PickedMedia], reporting progress as it writes. It
 * derives its length from the file's reported size when available, so the
 * request has a known `Content-Length`; otherwise it is chunked. The bytes are
 * streamed from [PickedMedia.openStream] directly into the sink, so nothing is
 * buffered in memory.
 */
private class ProgressRequestBody(
    private val file: PickedMedia,
    private val contentType: String,
    private val onProgress: (Long, Long?) -> Unit,
) : RequestBody() {

    override fun contentType() = contentType.toMediaTypeOrNull()

    override fun contentLength(): Long = file.sizeBytes ?: -1L

    override fun writeTo(sink: BufferedSink) {
        val total = file.sizeBytes
        file.openStream().use { input ->
            input.source().use { source ->
                var written = 0L
                val buffer = okio.Buffer()
                while (true) {
                    val read = source.read(buffer, BUFFER_SIZE)
                    if (read == -1L) break
                    sink.write(buffer, read)
                    written += read
                    onProgress(written, total)
                }
            }
        }
    }

    private companion object {
        const val BUFFER_SIZE = 64L * 1024L
    }
}
