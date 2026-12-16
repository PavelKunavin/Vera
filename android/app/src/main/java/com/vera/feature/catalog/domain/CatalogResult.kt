package com.vera.feature.catalog.domain

/** Outcome of a catalog operation. */
sealed interface CatalogResult<out T> {

    /** The operation succeeded and [value] is the result. */
    data class Success<T>(val value: T) : CatalogResult<T>

    /** The operation failed; [error] describes why. */
    data class Failure(val error: CatalogError) : CatalogResult<Nothing>
}
