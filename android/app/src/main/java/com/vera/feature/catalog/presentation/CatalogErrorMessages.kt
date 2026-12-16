package com.vera.feature.catalog.presentation

import com.vera.feature.catalog.domain.CatalogError

/**
 * Turns a domain [CatalogError] into a short, user-facing message. It never
 * exposes backend internals or raw error strings.
 */
fun CatalogError.toUserMessage(): String = when (this) {
    CatalogError.NoSession, CatalogError.Unauthorized ->
        "Your session has expired. Please sign in again."
    CatalogError.NotFound ->
        "This title is not available. It may have been removed."
    CatalogError.Forbidden ->
        "You do not have permission to manage the catalog."
    CatalogError.Network ->
        "Cannot reach the server. Check your connection and try again."
    CatalogError.Server ->
        "Something went wrong on the server. Please try again."
    is CatalogError.Validation -> when (code) {
        "invalid_input" -> "Check the film details and try again."
        else -> "Please check your input and try again."
    }
}
