package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.catalog.domain.CatalogError

/**
 * Maps a transport failure to a domain error, shared by both catalog
 * repositories so they fail identically. 404 and 403 are distinguished by the
 * backend's stable error envelope codes, because [ApiException.Validation]
 * intentionally carries no HTTP status.
 */
internal fun ApiException.toCatalogError(): CatalogError = when (this) {
    is ApiException.Unauthorized -> CatalogError.Unauthorized
    is ApiException.Network -> CatalogError.Network
    is ApiException.Server -> CatalogError.Server
    is ApiException.Validation -> when (code) {
        "not_found", "content_unavailable" -> CatalogError.NotFound
        "forbidden" -> CatalogError.Forbidden
        else -> CatalogError.Validation(code = code, message = message)
    }
}
