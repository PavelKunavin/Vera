package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.PickedMedia
import java.io.ByteArrayInputStream
import java.io.InputStream
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** A picked file backed by a byte array, used only by these repository tests. */
private class FakePickedMedia(
    override val displayName: String = "film.mp4",
    override val sizeBytes: Long? = 11,
    override val declaredContentType: String? = null,
    private val bytes: ByteArray = ByteArray(11) { it.toByte() },
) : PickedMedia {
    override fun openStream(): InputStream = ByteArrayInputStream(bytes)
}

private val SAMPLE_ASSET = MediaAsset(
    id = "asset-1",
    kind = MediaKind.Video,
    contentId = "content-1",
    originalFilename = "film.mp4",
    contentType = "video/mp4",
    sizeBytes = 11,
)

/**
 * A scripted, in-memory [MediaRemoteDataSource] for repository tests. It records
 * the token and arguments it was called with and can fail.
 */
private class FakeMediaRemoteDataSource(
    var result: MediaAsset = SAMPLE_ASSET,
    var error: Throwable? = null,
) : MediaRemoteDataSource {

    var lastToken: String? = null
        private set
    var lastKind: MediaKind? = null
        private set
    var lastFile: PickedMedia? = null
        private set
    var lastContentId: String? = null
        private set
    var lastReplace: Boolean? = null
        private set
    var lastContentType: String? = null
        private set
    var uploadCalls = 0
        private set

    override fun upload(
        token: String,
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        contentType: String,
        onProgress: (Long, Long?) -> Unit,
    ): MediaAsset {
        lastToken = token
        lastKind = kind
        lastFile = file
        lastContentId = contentId
        lastReplace = replace
        lastContentType = contentType
        uploadCalls++
        error?.let { throw it }
        return result
    }
}

/**
 * JVM tests for [DefaultMediaRepository]. They prove the token handling, the
 * content-type resolution and the error mapping without HTTP or Android.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class DefaultMediaRepositoryTest {

    private val dispatcher = StandardTestDispatcher()

    private fun repo(
        remote: FakeMediaRemoteDataSource = FakeMediaRemoteDataSource(),
        token: String? = "admin-token",
    ) = DefaultMediaRepository(
        remote = remote,
        tokenStorage = FakeTokenStorageForCatalog(token),
        ioDispatcher = dispatcher,
    )

    @Test
    fun `upload sends the token and the asset arguments`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource()
        val file = FakePickedMedia(displayName = "poster.png", declaredContentType = "image/png")

        val result = repo(remote).upload(
            kind = MediaKind.Poster,
            file = file,
            contentId = "content-1",
            replace = true,
        )

        assertTrue(result is CatalogResult.Success)
        assertEquals("admin-token", remote.lastToken)
        assertEquals(MediaKind.Poster, remote.lastKind)
        assertEquals("content-1", remote.lastContentId)
        assertEquals(true, remote.lastReplace)
        assertEquals(file, remote.lastFile)
    }

    @Test
    fun `a provider image type is used when the backend allows it`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource()
        repo(remote).upload(
            kind = MediaKind.Poster,
            file = FakePickedMedia(declaredContentType = "image/png; charset=binary"),
            contentId = null,
            replace = false,
        )

        assertEquals("image/png", remote.lastContentType)
    }

    @Test
    fun `an unknown declared type falls back to the kind default`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource()
        repo(remote).upload(
            kind = MediaKind.Video,
            file = FakePickedMedia(declaredContentType = "application/octet-stream"),
            contentId = null,
            replace = false,
        )

        assertEquals("video/mp4", remote.lastContentType)
    }

    @Test
    fun `a missing declared type falls back to the kind default`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource()
        repo(remote).upload(
            kind = MediaKind.Poster,
            file = FakePickedMedia(declaredContentType = null),
            contentId = null,
            replace = false,
        )

        assertEquals("image/jpeg", remote.lastContentType)
    }

    @Test
    fun `a missing token is a NoSession failure without an upload`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource()
        val result = repo(remote, token = null).upload(
            kind = MediaKind.Video,
            file = FakePickedMedia(),
            contentId = null,
            replace = false,
        )

        assertEquals(CatalogResult.Failure(CatalogError.NoSession), result)
        assertEquals(0, remote.uploadCalls)
    }

    @Test
    fun `an oversize rejection maps to a validation error`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource(error = ApiException.Validation("payload_too_large", "too big"))
        val result = repo(remote).upload(
            kind = MediaKind.Video,
            file = FakePickedMedia(),
            contentId = null,
            replace = false,
        )

        assertTrue(result is CatalogResult.Failure)
        assertEquals(
            CatalogError.Validation("payload_too_large", "too big"),
            (result as CatalogResult.Failure).error,
        )
    }

    @Test
    fun `a forbidden upload maps to Forbidden`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource(
            error = ApiException.Validation("forbidden", "administrator role required"),
        )
        val result = repo(remote).upload(
            kind = MediaKind.Poster,
            file = FakePickedMedia(),
            contentId = null,
            replace = false,
        )

        assertEquals(CatalogResult.Failure(CatalogError.Forbidden), result)
    }

    @Test
    fun `an unexpected exception maps to a server error`() = runTest(dispatcher) {
        val remote = FakeMediaRemoteDataSource(error = IllegalStateException("boom"))
        val result = repo(remote).upload(
            kind = MediaKind.Video,
            file = FakePickedMedia(),
            contentId = null,
            replace = false,
        )

        assertEquals(CatalogResult.Failure(CatalogError.Server), result)
    }
}
