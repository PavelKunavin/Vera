package com.vera.feature.catalog.data

import com.vera.core.network.ApiException
import com.vera.feature.auth.domain.AuthTokenStorage
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.MediaRepository
import com.vera.feature.catalog.domain.PickedMedia
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Default [MediaRepository]. It reads the session token from the same encrypted
 * [AuthTokenStorage] the auth feature writes, runs the blocking upload on the IO
 * dispatcher and translates transport failures into domain errors.
 *
 * The declared upload type is chosen from the asset kind (a poster is served as
 * an image, a video as a video). The backend validates it against its allowlist
 * and refuses anything else, so a wrong guess surfaces as a clear
 * [CatalogError.Validation] rather than a silent mis-store. When the provider
 * reports a usable media type, it is preferred, because the backend's allowlist
 * includes several video containers.
 */
class DefaultMediaRepository(
    private val remote: MediaRemoteDataSource,
    private val tokenStorage: AuthTokenStorage,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) : MediaRepository {

    override suspend fun upload(
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        onProgress: (Long, Long?) -> Unit,
    ): CatalogResult<MediaAsset> = withContext(ioDispatcher) {
        val token = try {
            tokenStorage.load()
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (_: Exception) {
            null
        }
        if (token == null) {
            return@withContext CatalogResult.Failure(CatalogError.NoSession)
        }
        val contentType = resolveContentType(kind, file.declaredContentType)
        try {
            CatalogResult.Success(
                remote.upload(
                    token = token,
                    kind = kind,
                    file = file,
                    contentId = contentId,
                    replace = replace,
                    contentType = contentType,
                    onProgress = onProgress,
                ),
            )
        } catch (cancel: CancellationException) {
            throw cancel
        } catch (api: ApiException) {
            CatalogResult.Failure(api.toCatalogError())
        } catch (_: Exception) {
            CatalogResult.Failure(CatalogError.Server)
        }
    }

    /**
     * Picks the request Content-Type. A provider-supplied type is normalised
     * (lower-cased, parameters stripped) and used when it is one of the types the
     * backend allows for the kind; otherwise a safe default for the kind is sent,
     * and the backend gives the final verdict.
     */
    private fun resolveContentType(kind: MediaKind, declared: String?): String {
        val normalized = declared
            ?.substringBefore(';')
            ?.trim()
            ?.lowercase()
            .orEmpty()
        val allowed = allowedTypes(kind)
        if (normalized.isNotEmpty() && normalized in allowed) {
            return normalized
        }
        return allowed.first()
    }

    private fun allowedTypes(kind: MediaKind): List<String> = when (kind) {
        MediaKind.Poster -> listOf("image/jpeg", "image/png", "image/webp")
        MediaKind.Video -> listOf("video/mp4", "video/webm", "video/quicktime", "video/x-matroska")
    }
}
