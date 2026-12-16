package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.ContentType
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * JVM tests for the catalog repositories: the public read path, the administrator
 * path's token handling, argument passing and error mapping.
 */
class CatalogRepositoryTest {

    // --- Public catalog -----------------------------------------------------

    @Test
    fun `listContent maps items and takes no token`() = runTest {
        val remote = FakeCatalogRemoteDataSource(contentResult = listOf(FakeCatalogRemoteDataSource.SAMPLE_ITEM))
        val result = DefaultCatalogRepository(remote).listContent()

        assertTrue(result is CatalogResult.Success)
        assertEquals(1, (result as CatalogResult.Success).value.size)
        assertEquals("A Film", result.value.first().title)
        assertNull(remote.lastToken)
    }

    @Test
    fun `listContent passes the type filter`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        DefaultCatalogRepository(remote).listContent(ContentType.Movie)

        assertEquals(ContentType.Movie, remote.lastType)
    }

    @Test
    fun `getContent returns the item`() = runTest {
        val result = DefaultCatalogRepository(FakeCatalogRemoteDataSource()).getContent("id")

        assertEquals(CatalogResult.Success(FakeCatalogRemoteDataSource.SAMPLE_ITEM), result)
    }

    @Test
    fun `network failure maps to Network`() = runTest {
        val remote = FakeCatalogRemoteDataSource(contentError = ApiException.Network("timeout"))
        val result = DefaultCatalogRepository(remote).listContent()

        assertEquals(CatalogResult.Failure(CatalogError.Network), result)
    }

    @Test
    fun `not_found code maps to NotFound`() = runTest {
        val remote = FakeCatalogRemoteDataSource(
            contentOneError = ApiException.Validation(code = "not_found", message = "gone"),
        )
        val result = DefaultCatalogRepository(remote).getContent("x")

        assertEquals(CatalogResult.Failure(CatalogError.NotFound), result)
    }

    @Test
    fun `cancellation is rethrown`() = runTest {
        val remote = FakeCatalogRemoteDataSource(contentError = CancellationException("cancelled"))
        val thrown = runCatching { DefaultCatalogRepository(remote).listContent() }

        assertTrue(thrown.exceptionOrNull() is CancellationException)
    }

    // --- Administrative catalog --------------------------------------------

    @Test
    fun `listFilms passes the stored token and the status filter`() = runTest {
        val remote = FakeCatalogRemoteDataSource(filmsResult = listOf(FakeCatalogRemoteDataSource.SAMPLE_FILM))
        val storage = FakeTokenStorageForCatalog("admin-token")
        val result = DefaultAdminCatalogRepository(remote, storage).listFilms(FilmStatus.Hidden)

        assertTrue(result is CatalogResult.Success)
        assertEquals(1, (result as CatalogResult.Success).value.size)
        assertEquals("admin-token", remote.lastToken)
        assertEquals(FilmStatus.Hidden, remote.lastStatus)
    }

    @Test
    fun `listFilms without a session reports NoSession and calls no endpoint`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        val result = DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog(null)).listFilms()

        assertEquals(CatalogResult.Failure(CatalogError.NoSession), result)
        assertNull(remote.lastToken)
    }

    @Test
    fun `createFilm passes the draft and the token`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        val draft = FilmDraft(title = "New", durationMs = 60_000L)
        DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog("tok")).createFilm(draft)

        assertEquals("tok", remote.lastToken)
        assertEquals(draft, remote.lastDraft)
    }

    @Test
    fun `editFilm passes the film id and the draft`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog("tok"))
            .editFilm("film-1", FilmDraft(title = "Edited"))

        assertEquals("film-1", remote.lastFilmId)
        assertEquals("Edited", remote.lastDraft?.title)
    }

    @Test
    fun `publishFilm calls the publish endpoint`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog("tok")).publishFilm("film-1")

        assertEquals(1, remote.publishCalls)
        assertEquals(0, remote.unpublishCalls)
        assertEquals("film-1", remote.lastFilmId)
    }

    @Test
    fun `unpublishFilm calls the unpublish endpoint`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog("tok")).unpublishFilm("film-1")

        assertEquals(1, remote.unpublishCalls)
        assertEquals("film-1", remote.lastFilmId)
    }

    @Test
    fun `forbidden maps to Forbidden`() = runTest {
        val remote = FakeCatalogRemoteDataSource(
            filmsError = ApiException.Validation(code = "forbidden", message = "not an admin"),
        )
        val result = DefaultAdminCatalogRepository(remote, FakeTokenStorageForCatalog("tok")).listFilms()

        assertEquals(CatalogResult.Failure(CatalogError.Forbidden), result)
    }

    @Test
    fun `a token store read failure is treated as no session`() = runTest {
        val remote = FakeCatalogRemoteDataSource()
        val throwing = object : com.vera.feature.auth.domain.AuthTokenStorage {
            override fun load(): String? = throw IllegalStateException("keystore unavailable")
            override fun save(token: String) {}
            override fun clear() {}
        }
        val result = DefaultAdminCatalogRepository(remote, throwing).listFilms()

        assertEquals(CatalogResult.Failure(CatalogError.NoSession), result)
        assertNull(remote.lastToken)
    }
}
