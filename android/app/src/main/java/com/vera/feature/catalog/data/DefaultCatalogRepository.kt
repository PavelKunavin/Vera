package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.CatalogRepository
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.ContentType
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [CatalogRepository]. The public catalog read API needs no session, so
 * this repository holds no token store; it only translates transport failures
 * into domain errors. Every operation runs on [ioDispatcher], so blocking OkHttp
 * never runs on the UI thread; [CancellationException] is always rethrown.
 */
class DefaultCatalogRepository(
    private val remote: CatalogRemoteDataSource,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : CatalogRepository {

    override suspend fun listContent(type: ContentType?): CatalogResult<List<CatalogItem>> =
        run { remote.listContent(type) }

    override suspend fun getContent(contentId: String): CatalogResult<CatalogItem> =
        run { remote.getContent(contentId) }

    private suspend fun <T> run(block: () -> T): CatalogResult<T> = withContext(ioDispatcher) {
        try {
            CatalogResult.Success(block())
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            CatalogResult.Failure(api.toCatalogError())
        } catch (_: Exception) {
            CatalogResult.Failure(CatalogError.Server)
        }
    }
}
