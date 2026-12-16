package com.vera.feature.catalog.domain

/**
 * The read-only catalog contract used by the presentation layer. Implementations
 * live in the data layer and own HTTP.
 *
 * Reading the catalog is public (no session required) on the backend, so this
 * contract carries no token concerns; it is kept separate from the
 * administrative repository, which requires an administrator session.
 */
interface CatalogRepository {

    /** Lists published entries, newest first. [type] optionally restricts them. */
    suspend fun listContent(type: ContentType? = null): CatalogResult<List<CatalogItem>>

    /** Loads a single published entry. */
    suspend fun getContent(contentId: String): CatalogResult<CatalogItem>
}
