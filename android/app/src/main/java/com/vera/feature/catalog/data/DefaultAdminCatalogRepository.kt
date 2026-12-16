package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.catalog.domain.AdminCatalogRepository
import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [AdminCatalogRepository]. It reads the session token from the existing
 * [AuthTokenStorage] (the same encrypted store the auth feature writes) and
 * translates transport failures into domain errors. It does not itself check the
 * role: the backend enforces administrator rights server-side, and the
 * presentation layer only exposes these actions to an administrator.
 */
class DefaultAdminCatalogRepository(
    private val remote: CatalogRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : AdminCatalogRepository {

    override suspend fun listFilms(status: FilmStatus?): CatalogResult<List<AdminFilm>> =
        withToken { token -> remote.listFilms(token, status) }

    override suspend fun getFilm(filmId: String): CatalogResult<AdminFilm> =
        withToken { token -> remote.getFilm(token, filmId) }

    override suspend fun createFilm(draft: FilmDraft): CatalogResult<AdminFilm> =
        withToken { token -> remote.createFilm(token, draft) }

    override suspend fun editFilm(filmId: String, draft: FilmDraft): CatalogResult<AdminFilm> =
        withToken { token -> remote.editFilm(token, filmId, draft) }

    override suspend fun publishFilm(filmId: String): CatalogResult<AdminFilm> =
        withToken { token -> remote.publishFilm(token, filmId) }

    override suspend fun unpublishFilm(filmId: String): CatalogResult<AdminFilm> =
        withToken { token -> remote.unpublishFilm(token, filmId) }

    private suspend fun <T> withToken(block: (String) -> T): CatalogResult<T> = withContext(ioDispatcher) {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            null
        }
        if (token == null) {
            return@withContext CatalogResult.Failure(CatalogError.NoSession)
        }
        try {
            CatalogResult.Success(block(token))
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            CatalogResult.Failure(api.toCatalogError())
        } catch (_: Exception) {
            CatalogResult.Failure(CatalogError.Server)
        }
    }
}
