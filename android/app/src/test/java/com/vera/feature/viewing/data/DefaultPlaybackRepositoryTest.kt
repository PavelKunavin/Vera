package com.vera.feature.viewing.data

import com.vera.core.network.ApiException
import com.vera.feature.viewing.domain.PlaybackConflict
import com.vera.feature.viewing.domain.PlaybackStatus
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingResult
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for [DefaultPlaybackRepository]. They prove the token handling, the
 * command arguments, the conflict mapping and the video-source resolution
 * without HTTP.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class DefaultPlaybackRepositoryTest {

    private val dispatcher = StandardTestDispatcher()

    private fun repo(
        remote: FakePlaybackRemoteDataSource = FakePlaybackRemoteDataSource(),
        token: String? = "token-123",
    ) = DefaultPlaybackRepository(
        remote = remote,
        tokenStorage = FakeTokenStorageForViewing(token),
        videoUrl = { sessionId -> "http://localhost/viewing-sessions/$sessionId/video" },
        ioDispatcher = dispatcher,
    )

    @Test
    fun `getPlayback returns the snapshot with the stored token`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource()
        val result = repo(remote).getPlayback(FakePlaybackRemoteDataSource.SESSION_ID)

        assertTrue(result is ViewingResult.Success)
        val snapshot = (result as ViewingResult.Success).value
        assertEquals(PlaybackStatus.Playing, snapshot.state.status)
        assertEquals(FakePlaybackRemoteDataSource.DEFAULT_SAMPLE, snapshot.clockSample)
        assertEquals("token-123", remote.lastToken)
    }

    @Test
    fun `play sends the expected revision`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource()
        repo(remote).play(FakePlaybackRemoteDataSource.SESSION_ID, expectedRevision = 7)

        assertEquals(7L, remote.lastExpectedRevision)
    }

    @Test
    fun `seek sends the revision and the position`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource()
        repo(remote).seek(FakePlaybackRemoteDataSource.SESSION_ID, expectedRevision = 2, positionMs = 42_000)

        assertEquals(2L, remote.lastExpectedRevision)
        assertEquals(42_000L, remote.lastPositionMs)
    }

    @Test
    fun `a conflict carries the server's current state`() = runTest(dispatcher) {
        val current = FakePlaybackRemoteDataSource.SAMPLE_PLAYING.copy(revision = 9, positionMs = 8_000)
        val remote = FakePlaybackRemoteDataSource(conflict = current)

        val result = repo(remote).play(FakePlaybackRemoteDataSource.SESSION_ID, expectedRevision = 3)

        assertTrue(result is ViewingResult.Failure)
        val error = (result as ViewingResult.Failure).error
        assertTrue(error is PlaybackConflict)
        assertEquals(9L, (error as PlaybackConflict).current.revision)
    }

    @Test
    fun `a missing token is a NoSession failure without a call`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource()
        val result = repo(remote, token = null).getPlayback(FakePlaybackRemoteDataSource.SESSION_ID)

        assertEquals(ViewingResult.Failure(ViewingError.NoSession), result)
        assertEquals(0, remote.getCalls)
    }

    @Test
    fun `playback_unavailable becomes a conflict`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource(error = ApiException.Validation("playback_unavailable", "nope"))
        val result = repo(remote).getPlayback(FakePlaybackRemoteDataSource.SESSION_ID)

        assertTrue(result is ViewingResult.Failure)
        assertEquals(
            ViewingError.Conflict(code = "playback_unavailable", message = "nope"),
            (result as ViewingResult.Failure).error,
        )
    }

    @Test
    fun `the video source carries the authenticated url and header`() = runTest(dispatcher) {
        val result = repo().videoSource(FakePlaybackRemoteDataSource.SESSION_ID)

        assertTrue(result is ViewingResult.Success)
        val source = (result as ViewingResult.Success).value
        assertEquals(
            "http://localhost/viewing-sessions/${FakePlaybackRemoteDataSource.SESSION_ID}/video",
            source.url,
        )
        assertEquals("Bearer token-123", source.headers["Authorization"])
    }

    @Test
    fun `a missing token yields no video source`() = runTest(dispatcher) {
        val result = repo(token = null).videoSource(FakePlaybackRemoteDataSource.SESSION_ID)

        assertEquals(ViewingResult.Failure(ViewingError.NoSession), result)
    }

    @Test
    fun `an unexpected exception maps to a server error`() = runTest(dispatcher) {
        val remote = FakePlaybackRemoteDataSource(error = IllegalStateException("boom"))
        val result = repo(remote).getPlayback(FakePlaybackRemoteDataSource.SESSION_ID)

        assertEquals(ViewingResult.Failure(ViewingError.Server), result)
        assertNull(remote.lastPositionMs)
    }
}
