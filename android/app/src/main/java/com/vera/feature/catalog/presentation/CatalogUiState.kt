package com.vera.feature.catalog.presentation

import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogItem

/**
 * The state that drives the catalog browse/picker feature.
 *
 * The same screen serves two purposes: browsing the catalog for information, and
 * picking an item for a room. When [isPicking] is true the host asked for a
 * picker (the owner choosing a film), so selecting an item is offered; otherwise
 * the screen is read-only.
 */
data class CatalogUiState(
    val items: List<CatalogItem> = emptyList(),
    val isLoading: Boolean = false,
    val error: CatalogError? = null,
    val isPicking: Boolean = false,
) {
    /** True once a successful load produced an empty catalog. */
    val isEmpty: Boolean get() = !isLoading && error == null && items.isEmpty()
}
