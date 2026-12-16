package com.vera.feature.catalog.domain

/**
 * Domain-level catalog failures. Like the other features' errors it is
 * independent of HTTP and Android so it can be unit-tested on the JVM.
 */
sealed interface CatalogError {

    /** No session token is stored locally. Browsing is public, so this only
     * matters for authenticated operations. */
    data object NoSession : CatalogError

    /** The backend rejected the bearer token (HTTP 401). */
    data object Unauthorized : CatalogError

    /** The requested entry does not exist (HTTP 404). */
    data object NotFound : CatalogError

    /** The caller lacks the required role (HTTP 403). */
    data object Forbidden : CatalogError

    /** The request was rejected because of its content (HTTP 400/409/422). */
    data class Validation(val code: String?, val message: String?) : CatalogError

    /** A temporary failure: the request did not reach the backend. */
    data object Network : CatalogError

    /** The backend failed or returned something the client cannot interpret. */
    data object Server : CatalogError
}
