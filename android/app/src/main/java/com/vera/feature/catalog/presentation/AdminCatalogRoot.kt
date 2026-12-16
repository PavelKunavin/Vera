package com.vera.feature.catalog.presentation

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.vera.feature.catalog.domain.FilmStatus
import com.vera.feature.catalog.domain.MediaKind

/**
 * Top-level entry for the administrator's film-management section. It loads the
 * film list when it appears and returns control to the host when the session is
 * missing or rejected.
 */
@Composable
fun AdminCatalogRoot(
    viewModel: AdminCatalogViewModel,
    onClose: () -> Unit,
    onSessionExpired: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    val sessionExpired by viewModel.sessionExpired.collectAsStateWithLifecycle()

    LaunchedEffect(sessionExpired) {
        if (sessionExpired) onSessionExpired()
    }

    LaunchedEffect(Unit) {
        viewModel.loadFilms()
    }

    when (val s = state) {
        is AdminCatalogUiState.FilmList ->
            AdminFilmListScreen(
                state = s,
                onBack = onClose,
                onRetry = { viewModel.loadFilms(s.filter) },
                onFilterChange = { filter: FilmStatus? -> viewModel.loadFilms(filter) },
                onCreate = viewModel::startCreate,
                onEdit = viewModel::startEdit,
                onTogglePublished = { film -> viewModel.setPublished(film, publish = film.status != FilmStatus.Available) },
                modifier = modifier,
            )

        is AdminCatalogUiState.Editor ->
            FilmEditorScreen(
                state = s,
                onBack = viewModel::cancelEditor,
                onChange = viewModel::updateForm,
                onSubmit = viewModel::submitForm,
                onPickPoster = { file -> viewModel.pickMedia(MediaKind.Poster, file) },
                onPickVideo = { file -> viewModel.pickMedia(MediaKind.Video, file) },
                onCancelUpload = viewModel::cancelUpload,
                onRetryUpload = viewModel::retryUpload,
                onClearMedia = viewModel::clearMedia,
                modifier = modifier,
            )
    }
}
