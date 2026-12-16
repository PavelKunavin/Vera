package com.vera.feature.catalog.presentation

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.FilmStatus

/**
 * The administrator's film-management screen: the list of films (including
 * hidden ones) with publish/hide actions, and access to the create/edit form.
 * It is stateless.
 */
@Composable
fun AdminFilmListScreen(
    state: AdminCatalogUiState.FilmList,
    onBack: () -> Unit,
    onRetry: () -> Unit,
    onFilterChange: (FilmStatus?) -> Unit,
    onCreate: () -> Unit,
    onEdit: (AdminFilm) -> Unit,
    onTogglePublished: (AdminFilm) -> Unit,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier.padding(24.dp)) {
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            TextButton(onClick = onBack) { Text("Back") }
        }
        Spacer(Modifier.height(8.dp))
        Text(
            text = "Manage films",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = "Add films, edit their details, and publish or hide them.",
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )

        Spacer(Modifier.height(16.dp))

        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            FilterChip(
                selected = state.filter == null,
                onClick = { onFilterChange(null) },
                label = { Text("All") },
            )
            FilterChip(
                selected = state.filter == FilmStatus.Available,
                onClick = { onFilterChange(FilmStatus.Available) },
                label = { Text("Published") },
            )
            FilterChip(
                selected = state.filter == FilmStatus.Hidden,
                onClick = { onFilterChange(FilmStatus.Hidden) },
                label = { Text("Hidden") },
            )
        }

        Spacer(Modifier.height(16.dp))

        if (state.actionError != null) {
            Text(
                text = state.actionError.toUserMessage(),
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.error,
                modifier = Modifier.fillMaxWidth(),
            )
            Spacer(Modifier.height(12.dp))
        }

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            when {
                state.isLoading -> CenteredMessage("Loading films…", showProgress = true)

                state.error != null -> ErrorState(state.error.toUserMessage(), onRetry)

                state.isEmpty -> CenteredMessage("No films yet. Add your first one.", showProgress = false)

                else -> LazyColumn(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    items(state.films, key = { it.id }) { film ->
                        FilmRow(
                            film = film,
                            onEdit = { onEdit(film) },
                            onTogglePublished = { onTogglePublished(film) },
                        )
                    }
                }
            }
        }

        Spacer(Modifier.height(16.dp))
        Button(onClick = onCreate, modifier = Modifier.fillMaxWidth().height(52.dp)) {
            Text("Add a film")
        }
    }
}

@Composable
private fun FilmRow(film: AdminFilm, onEdit: () -> Unit, onTogglePublished: () -> Unit) {
    Card(modifier = Modifier.fillMaxWidth()) {
        Column(modifier = Modifier.padding(16.dp)) {
            Text(text = film.title, style = MaterialTheme.typography.titleMedium)
            Spacer(Modifier.height(4.dp))
            Text(
                text = if (film.status == FilmStatus.Available) "Published" else "Hidden",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            Spacer(Modifier.height(12.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedButton(onClick = onEdit) { Text("Edit") }
                Button(onClick = onTogglePublished) {
                    Text(if (film.status == FilmStatus.Available) "Hide" else "Publish")
                }
            }
        }
    }
}

@Composable
private fun ErrorState(message: String, onRetry: () -> Unit) {
    CenteredColumn {
        Text(
            text = "Could not load films",
            style = MaterialTheme.typography.titleMedium,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            text = message,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(20.dp))
        OutlinedButton(onClick = onRetry) { Text("Try again") }
    }
}

@Composable
private fun CenteredMessage(text: String, showProgress: Boolean) {
    CenteredColumn {
        if (showProgress) {
            CircularProgressIndicator()
            Spacer(Modifier.height(16.dp))
        }
        Text(
            text = text,
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            textAlign = TextAlign.Center,
        )
    }
}

@Composable
private fun CenteredColumn(content: @Composable () -> Unit) {
    Box(modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()), contentAlignment = Alignment.Center) {
        Column(
            modifier = Modifier.fillMaxWidth().widthIn(max = 420.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            content()
        }
    }
}
