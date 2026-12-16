package com.vera.feature.catalog.presentation

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import com.vera.feature.catalog.domain.PickedMedia
import java.io.InputStream

/**
 * A [PickedMedia] backed by an Android content [Uri] from the Storage Access
 * Framework picker.
 *
 * It reads the file's display name and size from the content resolver (a SAF
 * URI's path is opaque, so the resolver's metadata is the only reliable source)
 * and opens the bytes lazily, once per upload attempt. It never reads the whole
 * file into memory and never requests a broad storage permission: the picker
 * grants access to the single chosen document, which is all that is needed.
 */
class UriPickedMedia(
    private val context: Context,
    private val uri: Uri,
) : PickedMedia {

    override val displayName: String by lazy { queryName() ?: fallbackName() }

    override val sizeBytes: Long? by lazy { querySize() }

    override val declaredContentType: String? by lazy {
        context.contentResolver.getType(uri)
    }

    override fun openStream(): InputStream =
        context.contentResolver.openInputStream(uri)
            ?: throw java.io.IOException("cannot open the selected file")

    private fun queryName(): String? =
        query { cursor ->
            val index = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
            if (index >= 0 && cursor.moveToFirst()) cursor.getString(index) else null
        }

    private fun querySize(): Long? =
        query { cursor ->
            val index = cursor.getColumnIndex(OpenableColumns.SIZE)
            if (index >= 0 && cursor.moveToFirst() && !cursor.isNull(index)) {
                cursor.getLong(index)
            } else {
                null
            }
        }

    private fun <T> query(read: (android.database.Cursor) -> T): T? =
        try {
            context.contentResolver.query(uri, null, null, null, null)?.use(read)
        } catch (_: Exception) {
            null
        }

    /** A last-resort name when the provider reports none. */
    private fun fallbackName(): String = uri.lastPathSegment?.substringAfterLast('/') ?: "file"
}
