package com.vera.feature.viewing.data

import com.vera.core.network.ApiException
import com.vera.feature.viewing.domain.ViewingError
import com.vera.feature.viewing.domain.ViewingResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for the viewing + billing repository: token handling, argument
 * passing (including idempotency keys) and error mapping.
 */
class DefaultViewingRepositoryTest {

    private fun repo(
        remote: FakeViewingRemoteDataSource = FakeViewingRemoteDataSource(),
        storage: FakeTokenStorageForViewing = FakeTokenStorageForViewing(),
    ) = DefaultViewingRepository(remote = remote, tokenStorage = storage)

    @Test
    fun `listRoomSessions passes the stored token and room`() = runTest {
        val remote = FakeViewingRemoteDataSource(
            sessionsResult = listOf(FakeViewingRemoteDataSource.SAMPLE_SESSION),
        )
        val result = repo(remote, FakeTokenStorageForViewing("tok")).listRoomSessions("room-1")

        assertTrue(result is ViewingResult.Success)
        assertEquals(1, (result as ViewingResult.Success).value.size)
        assertEquals("tok", remote.lastToken)
        assertEquals("room-1", remote.lastRoomId)
    }

    @Test
    fun `createSession passes the room, content and territory`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        repo(remote, FakeTokenStorageForViewing("tok"))
            .createSession("room-1", "content-1", "DE")

        assertEquals("room-1", remote.lastRoomId)
        assertEquals("DE", remote.lastTerritory)
    }

    @Test
    fun `createPayment passes the idempotency key as a header`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        repo(remote, FakeTokenStorageForViewing("tok"))
            .createPayment("s1", 599L, "USD", "key-1")

        assertEquals("key-1", remote.lastIdempotencyKey)
        assertEquals(599L, remote.lastAmountMinor)
        assertEquals("USD", remote.lastCurrency)
        assertEquals(1, remote.createPaymentCalls)
    }

    @Test
    fun `simulatePaymentSuccess passes the idempotency key`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        repo(remote, FakeTokenStorageForViewing("tok")).simulatePaymentSuccess("p1", "sim-key")

        assertEquals("sim-key", remote.lastIdempotencyKey)
        assertEquals(1, remote.simulateCalls)
    }

    @Test
    fun `confirmPayment calls the confirm endpoint`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        repo(remote, FakeTokenStorageForViewing("tok")).confirmPayment("s1")

        assertEquals(1, remote.confirmCalls)
        assertEquals("s1", remote.lastSessionId)
    }

    @Test
    fun `startSession and endSession call their endpoints`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        repo(remote, FakeTokenStorageForViewing("tok")).startSession("s1")
        repo(remote, FakeTokenStorageForViewing("tok")).endSession("s1")

        assertEquals(1, remote.startCalls)
        assertEquals(1, remote.endCalls)
    }

    @Test
    fun `joinSession returns the participant`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForViewing("tok")).joinSession("s1")

        assertEquals(ViewingResult.Success(FakeViewingRemoteDataSource.SAMPLE_PARTICIPANT), result)
    }

    @Test
    fun `no session short-circuits without calling the endpoint`() = runTest {
        val remote = FakeViewingRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForViewing(null)).createSession("r", "c", "US")

        assertEquals(ViewingResult.Failure(ViewingError.NoSession), result)
        assertNull(remote.lastToken)
    }

    @Test
    fun `unauthorized maps to Unauthorized`() = runTest {
        val remote = FakeViewingRemoteDataSource(
            sessionsError = ApiException.Unauthorized(code = "unauthorized", message = "expired"),
        )
        val result = repo(remote, FakeTokenStorageForViewing("tok")).listRoomSessions("r")

        assertEquals(ViewingResult.Failure(ViewingError.Unauthorized), result)
    }

    @Test
    fun `forbidden maps to Forbidden`() = runTest {
        val remote = FakeViewingRemoteDataSource(
            sessionError = ApiException.Validation(code = "forbidden", message = "only the organiser"),
        )
        val result = repo(remote, FakeTokenStorageForViewing("tok")).confirmPayment("s1")

        assertEquals(ViewingResult.Failure(ViewingError.Forbidden), result)
    }

    @Test
    fun `content_unavailable maps to NotFound`() = runTest {
        val remote = FakeViewingRemoteDataSource(
            sessionError = ApiException.Validation(code = "content_unavailable", message = "gone"),
        )
        val result = repo(remote, FakeTokenStorageForViewing("tok")).createSession("r", "c", "US")

        assertEquals(ViewingResult.Failure(ViewingError.NotFound), result)
    }

    @Test
    fun `a state conflict maps to Conflict with its code`() = runTest {
        val remote = FakeViewingRemoteDataSource(
            sessionError = ApiException.Validation(code = "payment_not_paid", message = "not paid"),
        )
        val result = repo(remote, FakeTokenStorageForViewing("tok")).confirmPayment("s1")

        assertEquals(
            ViewingResult.Failure(ViewingError.Conflict(code = "payment_not_paid", message = "not paid")),
            result,
        )
    }

    @Test
    fun `network failure maps to Network`() = runTest {
        val remote = FakeViewingRemoteDataSource(sessionsError = ApiException.Network("timeout"))
        val result = repo(remote, FakeTokenStorageForViewing("tok")).listRoomSessions("r")

        assertEquals(ViewingResult.Failure(ViewingError.Network), result)
    }

    @Test
    fun `cancellation is rethrown`() = runTest {
        val remote = FakeViewingRemoteDataSource(sessionsError = CancellationException("cancelled"))
        val thrown = runCatching { repo(remote, FakeTokenStorageForViewing("tok")).listRoomSessions("r") }

        assertTrue(thrown.exceptionOrNull() is CancellationException)
    }
}
