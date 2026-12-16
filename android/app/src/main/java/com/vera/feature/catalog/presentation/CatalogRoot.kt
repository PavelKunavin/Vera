package com.vera.feature.catalog.presentation

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.vera.feature.catalog.domain.CatalogItem

/**
 * Top-level entry for browsing or picking from the catalog. It loads the catalog
 * when it appears and, while picking, reports the chosen item through [onPicked]
 * exactly once, then closes itself via [onClose].
 */
@Composable
fun CatalogRoot(
    viewModel: CatalogViewModel,
    isPicking: Boolean,
    onClose: () -> Unit,
    onPicked: (CatalogItem) -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val picked by viewModel.picked.collectAsStateWithLifecycle()

    LaunchedEffect(isPicking) {
        viewModel.load(isPicking = isPicking)
    }

    LaunchedEffect(picked) {
        val item = picked ?: return@LaunchedEffect
        viewModel.consumePick()
        onPicked(item)
    }

    CatalogScreen(
        state = state,
        onBack = onClose,
        onRetry = { viewModel.load(isPicking = isPicking) },
        onSelect = viewModel::select,
        modifier = modifier,
    )
}
