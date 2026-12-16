package com.vera.feature.catalog.presentation

import android.content.Context
import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.platform.LocalContext
import com.vera.feature.catalog.domain.PickedMedia

/**
 * Hosts the Storage Access Framework pickers for the film form.
 *
 * Each picker requests exactly one document of the relevant MIME family and
 * reports the chosen file as a [PickedMedia]. SAF grants a per-document access
 * that survives process recreation through the activity result, so no broad
 * storage permission is requested and the file is readable only where the form
 * needs it. When the user cancels the picker, nothing is reported.
 *
 * The poster and video callbacks are kept distinct, so the caller never has to
 * infer the kind from the file: the picked file is routed to the button that
 * launched the picker.
 */
class MediaPickerLauncher internal constructor(
    val pickPoster: () -> Unit,
    val pickVideo: () -> Unit,
)

@Composable
fun rememberMediaPicker(
    onPosterPicked: (PickedMedia) -> Unit,
    onVideoPicked: (PickedMedia) -> Unit,
): MediaPickerLauncher {
    val context = LocalContext.current

    val posterLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument(),
    ) { uri: Uri? ->
        uri?.let { onPosterPicked(it.toPickedMedia(context)) }
    }

    val videoLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument(),
    ) { uri: Uri? ->
        uri?.let { onVideoPicked(it.toPickedMedia(context)) }
    }

    return remember(onPosterPicked, onVideoPicked) {
        MediaPickerLauncher(
            pickPoster = { posterLauncher.launch(IMAGE_MIME_TYPES) },
            pickVideo = { videoLauncher.launch(VIDEO_MIME_TYPES) },
        )
    }
}

private fun Uri.toPickedMedia(context: Context): PickedMedia = UriPickedMedia(context, this)

private val IMAGE_MIME_TYPES = arrayOf("image/*")
private val VIDEO_MIME_TYPES = arrayOf("video/*")
