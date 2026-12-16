package com.vera.feature.catalog.presentation

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.PickedMedia

/**
 * The create/edit-a-film form. Only a title is required locally; the backend
 * enforces the remaining rules (lengths, ranges, licence binding). A new film is
 * created hidden and must be published explicitly.
 *
 * The poster and the video are chosen with the system file picker and uploaded
 * immediately; the form stores the asset ids the backend returns. An upload
 * shows its own progress, can be cancelled while running and retried after a
 * failure, and can be removed. The rest of the form is stateless.
 */
@Composable
fun FilmEditorScreen(
    state: AdminCatalogUiState.Editor,
    onBack: () -> Unit,
    onChange: ((FilmFormState) -> FilmFormState) -> Unit,
    onSubmit: () -> Unit,
    onPickPoster: (PickedMedia) -> Unit,
    onPickVideo: (PickedMedia) -> Unit,
    onCancelUpload: (MediaKind) -> Unit,
    onRetryUpload: (MediaKind) -> Unit,
    onClearMedia: (MediaKind) -> Unit,
    modifier: Modifier = Modifier,
) {
    val form = state.form
    val isEditing = state.filmId != null

    // The SAF pickers report a chosen file through these stable callbacks; each
    // picker routes to the slot that launched it, so the kind is never inferred.
    val picker = rememberMediaPicker(
        onPosterPicked = onPickPoster,
        onVideoPicked = onPickVideo,
    )

    Column(
        modifier = modifier
            .widthIn(max = 480.dp)
            .verticalScroll(rememberScrollState())
            .padding(24.dp),
    ) {
        TextButton(onClick = onBack, enabled = !form.isSubmitting) { Text("Back") }

        Spacer(Modifier.height(8.dp))
        Text(
            text = if (isEditing) "Edit film" else "New film",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(4.dp))
        Text(
            text = if (isEditing) {
                "Update the film's details. Status is changed from the list."
            } else {
                "A new film starts hidden until you publish it."
            },
            style = MaterialTheme.typography.bodyMedium,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )

        Spacer(Modifier.height(24.dp))

        OutlinedTextField(
            value = form.title,
            onValueChange = { value -> onChange { it.copy(title = value) } },
            label = { Text("Title") },
            singleLine = true,
            enabled = !form.isSubmitting,
            modifier = Modifier.fillMaxWidth(),
        )

        Spacer(Modifier.height(12.dp))

        OutlinedTextField(
            value = form.description,
            onValueChange = { value -> onChange { it.copy(description = value) } },
            label = { Text("Description") },
            enabled = !form.isSubmitting,
            minLines = 3,
            modifier = Modifier.fillMaxWidth(),
        )

        Spacer(Modifier.height(16.dp))

        MediaSlot(
            title = "Poster",
            kind = MediaKind.Poster,
            hint = "Pick an image to show in the catalog.",
            slot = form.poster,
            enabled = !form.isSubmitting,
            onPick = picker.pickPoster,
            onCancel = { onCancelUpload(MediaKind.Poster) },
            onRetry = { onRetryUpload(MediaKind.Poster) },
            onClear = { onClearMedia(MediaKind.Poster) },
        )

        Spacer(Modifier.height(16.dp))

        Row2 {
            OutlinedTextField(
                value = form.releaseYear,
                onValueChange = { value -> onChange { it.copy(releaseYear = value.filter(Char::isDigit)) } },
                label = { Text("Release year") },
                singleLine = true,
                enabled = !form.isSubmitting,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Next),
                modifier = Modifier.weight(1f),
            )
            Spacer(Modifier.width(12.dp))
            OutlinedTextField(
                value = form.durationMinutes,
                onValueChange = { value -> onChange { it.copy(durationMinutes = value.filter(Char::isDigit)) } },
                label = { Text("Duration (min)") },
                singleLine = true,
                enabled = !form.isSubmitting,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number, imeAction = ImeAction.Next),
                modifier = Modifier.weight(1f),
            )
        }

        Spacer(Modifier.height(16.dp))

        MediaSlot(
            title = "Video",
            kind = MediaKind.Video,
            hint = "Pick the film's video file. It is uploaded to the server, not kept on the phone.",
            slot = form.video,
            enabled = !form.isSubmitting,
            onPick = picker.pickVideo,
            onCancel = { onCancelUpload(MediaKind.Video) },
            onRetry = { onRetryUpload(MediaKind.Video) },
            onClear = { onClearMedia(MediaKind.Video) },
        )

        Spacer(Modifier.height(16.dp))

        OutlinedTextField(
            value = form.licenseTermsVersionId,
            onValueChange = { value -> onChange { it.copy(licenseTermsVersionId = value) } },
            label = { Text("Licence terms version id") },
            singleLine = true,
            enabled = !form.isSubmitting,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { onSubmit() }),
            modifier = Modifier.fillMaxWidth(),
        )

        if (form.error != null) {
            Spacer(Modifier.height(16.dp))
            Text(
                text = form.error.toUserMessage(),
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.error,
                textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        Spacer(Modifier.height(24.dp))

        Button(
            onClick = onSubmit,
            enabled = form.canSubmit,
            modifier = Modifier.fillMaxWidth().height(52.dp),
        ) {
            if (form.isSubmitting) {
                CircularProgressIndicator(
                    modifier = Modifier.height(20.dp),
                    strokeWidth = 2.dp,
                    color = MaterialTheme.colorScheme.onPrimary,
                )
            } else {
                Text(if (isEditing) "Save" else "Create")
            }
        }

        Spacer(Modifier.height(8.dp))

        TextButton(onClick = onBack, enabled = !form.isSubmitting) { Text("Cancel") }

        Spacer(Modifier.height(24.dp))
    }
}

/**
 * One media slot: the pick button, the chosen file's name and size, an upload
 * progress bar with a cancel action, a retry after a failure, and a remove
 * action. It is stateless, driven entirely by [slot].
 */
@Composable
private fun MediaSlot(
    title: String,
    kind: MediaKind,
    hint: String,
    slot: MediaSlotState,
    enabled: Boolean,
    onPick: () -> Unit,
    onCancel: () -> Unit,
    onRetry: () -> Unit,
    onClear: () -> Unit,
) {
    Column(modifier = Modifier.fillMaxWidth()) {
        Text(text = title, style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.height(4.dp))
        Text(
            text = hint,
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
        )
        Spacer(Modifier.height(8.dp))

        when {
            slot.isUploading -> {
                val file = slot.file
                Text(
                    text = file?.let { "Uploading ${it.displayName}" } ?: "Uploading…",
                    style = MaterialTheme.typography.bodyMedium,
                )
                Spacer(Modifier.height(6.dp))
                val progress = slot.progress
                if (progress != null) {
                    LinearProgressIndicator(
                        progress = { progress },
                        modifier = Modifier.fillMaxWidth(),
                    )
                } else {
                    LinearProgressIndicator(modifier = Modifier.fillMaxWidth())
                }
                Spacer(Modifier.height(4.dp))
                Text(
                    text = progressText(slot.bytesUploaded, slot.totalBytes),
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                Spacer(Modifier.height(8.dp))
                OutlinedButton(onClick = onCancel) { Text("Cancel upload") }
            }

            slot.asset != null -> {
                Text(
                    text = slot.asset.originalFilename.ifBlank { "Uploaded $title".lowercase() },
                    style = MaterialTheme.typography.bodyMedium,
                )
                if (slot.asset.sizeBytes > 0) {
                    Spacer(Modifier.height(2.dp))
                    Text(
                        text = formatBytes(slot.asset.sizeBytes),
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
                Spacer(Modifier.height(8.dp))
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedButton(onClick = onPick, enabled = enabled) { Text("Replace") }
                    TextButton(onClick = onClear, enabled = enabled) { Text("Remove") }
                }
            }

            else -> {
                if (slot.file != null) {
                    // A file is chosen but not yet uploaded (no media backend, or
                    // the upload has not started). The name is still shown.
                    Text(
                        text = slot.file.displayName,
                        style = MaterialTheme.typography.bodyMedium,
                    )
                    Spacer(Modifier.height(8.dp))
                }
                OutlinedButton(onClick = onPick, enabled = enabled) { Text("Choose file") }
            }
        }

        if (slot.error != null && !slot.isUploading) {
            Spacer(Modifier.height(8.dp))
            Text(
                text = slot.error.toUserMessage(),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.error,
            )
            Spacer(Modifier.height(6.dp))
            OutlinedButton(onClick = onRetry, enabled = enabled) { Text("Retry upload") }
        }
    }
}

/** Formats a byte count as a short human-readable size. */
private fun formatBytes(bytes: Long): String = when {
    bytes >= 1024L * 1024 * 1024 -> "%.1f GB".format(bytes / (1024.0 * 1024 * 1024))
    bytes >= 1024L * 1024 -> "%.1f MB".format(bytes / (1024.0 * 1024))
    bytes >= 1024L -> "%.0f KB".format(bytes / 1024.0)
    else -> "$bytes B"
}

/** The progress caption: either "x / y" when the size is known, or the bytes. */
private fun progressText(written: Long, total: Long?): String =
    if (total != null && total > 0) "${formatBytes(written)} / ${formatBytes(total)}" else formatBytes(written)

/** A small two-column row used for the numeric fields. */
@Composable
private fun Row2(content: @Composable RowScope.() -> Unit) {
    Row(
        modifier = Modifier.fillMaxWidth(),
        verticalAlignment = Alignment.CenterVertically,
        content = content,
    )
}
