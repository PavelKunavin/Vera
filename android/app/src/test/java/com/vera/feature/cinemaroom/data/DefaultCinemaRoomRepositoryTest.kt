package com.vera.feature.cinemaroom.data

import com.vera.core.network.ApiException
import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.CinemaRoomResult
import com.vera.feature.cinemaroom.domain.RoomRole
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM unit tests for the cinema room repository: token handling, error mapping
 * and the "no session" path. They use fakes, so no network or Android is
 * involved.
 */
class DefaultCinemaRoomRepositoryTest {

    private fun repo(
        remote: FakeCinemaRoomRemoteDataSource = FakeCinemaRoomRemoteDataSource(),
        storage: FakeTokenStorageForRooms = FakeTokenStorageForRooms(),
    ) = DefaultCinemaRoomRepository(remote = remote, tokenStorage = storage)

    @Test
    fun `listRooms passes the stored token and maps rooms`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource(
            roomsResult = listOf(FakeCinemaRoomRemoteDataSource.SAMPLE_SUMMARY),
        )
        val storage = FakeTokenStorageForRooms("tok-1")

        val result = repo(remote, storage).listRooms()

        assertTrue(result is CinemaRoomResult.Success)
        val rooms = (result as CinemaRoomResult.Success).value
        assertEquals(1, rooms.size)
        assertEquals(RoomRole.Owner, rooms.first().role)
        assertEquals("tok-1", remote.lastToken)
    }

    @Test
    fun `listRooms without a stored token reports NoSession and calls no endpoint`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForRooms(token = null)).listRooms()

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.NoSession), result)
        assertEquals(0, remote.listCalls)
    }

    @Test
    fun `createRoom trims the name before sending it`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote).createRoom("  My Room  ")

        assertTrue(result is CinemaRoomResult.Success)
        assertEquals("My Room", remote.lastCreatedName)
    }

    @Test
    fun `getRoom passes the requested id`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote).getRoom("room-123")

        assertTrue(result is CinemaRoomResult.Success)
        assertEquals("room-123", remote.lastRequestedRoomId)
    }

    @Test
    fun `setFilmManager passes the token, room and target account`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForRooms("tok-fm")).setFilmManager("room-1", "acct-9")

        assertTrue(result is CinemaRoomResult.Success)
        assertEquals("tok-fm", remote.lastToken)
        assertEquals("room-1", remote.lastRequestedRoomId)
        assertEquals("acct-9", remote.lastFilmManagerAccountId)
        assertEquals(1, remote.setFilmManagerCalls)
    }

    @Test
    fun `revokeFilmManager passes the token, room and target account`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForRooms("tok-fm")).revokeFilmManager("room-1", "acct-9")

        assertTrue(result is CinemaRoomResult.Success)
        assertEquals("tok-fm", remote.lastToken)
        assertEquals("room-1", remote.lastRequestedRoomId)
        assertEquals("acct-9", remote.lastFilmManagerAccountId)
        assertEquals(1, remote.revokeFilmManagerCalls)
    }

    @Test
    fun `a refused film-manager change maps to Forbidden`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            setFilmManagerError = ApiException.Validation(code = "forbidden", message = "not permitted")
        }
        val result = repo(remote).setFilmManager("room-1", "acct-9")

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.Forbidden), result)
    }

    @Test
    fun `a not_delegatable film-manager change keeps its code`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            setFilmManagerError = ApiException.Validation(code = "not_delegatable", message = "owner cannot be delegated")
        }
        val result = repo(remote).setFilmManager("room-1", "owner-id")

        val error = (result as CinemaRoomResult.Failure).error
        assertEquals(CinemaRoomError.Validation(code = "not_delegatable", message = "owner cannot be delegated"), error)
    }

    @Test
    fun `setFilmManager without a stored token reports NoSession and calls no endpoint`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val result = repo(remote, FakeTokenStorageForRooms(token = null)).setFilmManager("room-1", "acct-9")

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.NoSession), result)
        assertEquals(0, remote.setFilmManagerCalls)
    }

    @Test
    fun `unauthorized maps to Unauthorized and keeps no token assumptions`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            listError = ApiException.Unauthorized(code = "unauthorized", message = "invalid or expired session")
        }
        val result = repo(remote).listRooms()

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.Unauthorized), result)
    }

    @Test
    fun `not_found validation code maps to NotFound`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            getError = ApiException.Validation(code = "not_found", message = "cinema room not found")
        }
        val result = repo(remote).getRoom("missing")

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.NotFound), result)
    }

    @Test
    fun `forbidden validation code maps to Forbidden`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            createError = ApiException.Validation(code = "forbidden", message = "not permitted")
        }
        val result = repo(remote).createRoom("X")

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.Forbidden), result)
    }

    @Test
    fun `invalid_name validation code keeps its code`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            createError = ApiException.Validation(code = "invalid_name", message = "bad name")
        }
        val result = repo(remote).createRoom("")

        val error = (result as CinemaRoomResult.Failure).error
        assertEquals(CinemaRoomError.Validation(code = "invalid_name", message = "bad name"), error)
    }

    @Test
    fun `network failure maps to Network`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            listError = ApiException.Network("timeout")
        }
        val result = repo(remote).listRooms()

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.Network), result)
    }

    @Test
    fun `unexpected runtime failure maps to Server and does not propagate`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            listError = IllegalStateException("unexpected")
        }
        val result = repo(remote).listRooms()

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.Server), result)
    }

    @Test
    fun `cancellation is rethrown, not mapped to an error`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource().apply {
            getError = CancellationException("cancelled")
        }
        val thrown = runCatching { repo(remote).getRoom("r") }

        assertTrue(thrown.isFailure)
        assertTrue(thrown.exceptionOrNull() is CancellationException)
    }

    @Test
    fun `a token store read failure is treated as no session`() = runTest {
        val remote = FakeCinemaRoomRemoteDataSource()
        val throwingStorage = object : com.vera.feature.auth.domain.AuthTokenStorage {
            override fun load(): String? = throw IllegalStateException("keystore unavailable")
            override fun save(token: String) {}
            override fun clear() {}
        }
        val result = DefaultCinemaRoomRepository(remote = remote, tokenStorage = throwingStorage).listRooms()

        assertEquals(CinemaRoomResult.Failure(CinemaRoomError.NoSession), result)
        assertEquals(0, remote.listCalls)
        assertNull(remote.lastToken)
    }
}
