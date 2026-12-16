package com.vera.feature.catalog.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.CatalogRepository
import com.vera.feature.catalog.domain.CatalogResult
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * Owns the catalog browse/pick state. All backend work runs in [viewModelScope].
 *
 * Reading the catalog is public on the backend, so a rejected token is not
 * treated as a session error here: an anonymous browse is valid. When the feature
 * is used to pick a film for a room, [select] reports the chosen item back to the
 * caller, which owns the actual selection call.
 */
class CatalogViewModel(
    private val repository: CatalogRepository,
) : ViewModel() {

    private val _uiState = MutableStateFlow(CatalogUiState())
    val uiState: StateFlow<CatalogUiState> = _uiState.asStateFlow()

    /** A one-shot signal carrying the item the user picked while picking. */
    private val _picked = MutableStateFlow<CatalogItem?>(null)
    val picked: StateFlow<CatalogItem?> = _picked.asStateFlow()

    /**
     * The running load, so a newer load can replace an older one. A stale
     * response must never win: if the catalog is reloaded while an earlier
     * request is still in flight (for example the picker is reopened after a
     * film was published), the earlier request is cancelled and its result
     * discarded, so the screen always ends up showing the most recently
     * requested, freshest catalog rather than a stale snapshot.
     */
    private var loadJob: Job? = null

    /** Loads the published catalog. [isPicking] only changes what the UI offers. */
    fun load(isPicking: Boolean = false) {
        loadJob?.cancel()
        _uiState.value = CatalogUiState(isLoading = true, isPicking = isPicking)
        loadJob = viewModelScope.launch {
            val result = try {
                repository.listContent()
            } catch (cancel: CancellationException) {
                throw cancel
            } catch (_: Exception) {
                CatalogResult.Failure(CatalogError.Server)
            }
            when (result) {
                is CatalogResult.Success -> _uiState.value = CatalogUiState(items = result.value, isPicking = isPicking)
                is CatalogResult.Failure -> _uiState.value = CatalogUiState(error = result.error, isPicking = isPicking)
            }
        }
    }

    /** Reports the picked item to the host (a no-op when not picking). */
    fun select(item: CatalogItem) {
        if (!_uiState.value.isPicking) return
        _picked.value = item
    }

    /** Clears the one-shot pick signal once the host has consumed it. */
    fun consumePick() {
        _picked.value = null
    }
}
