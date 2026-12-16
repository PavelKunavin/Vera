package com.vera.feature.catalog.data

import com.google.gson.Gson
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.HttpExecutor
import com.vera.core.network.dto.AdminFilmDto
import com.vera.core.network.dto.AdminFilmListDto
import com.vera.core.network.dto.CatalogContentDto
import com.vera.core.network.dto.CatalogListDto
import com.vera.core.network.dto.FilmWriteRequestDto
import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.ContentType
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus

/**
 * The HTTP implementation of [CatalogRemoteDataSource]. It reuses the shared
 * [HttpClient] (the same OkHttp instance and timeouts as the other features) and
 * [HttpExecutor], so status handling, response closing and the no-retry policy
 * are identical across features. It holds no token state: the repository
 * supplies the bearer token for the administrative operations.
 */
class HttpCatalogRemoteDataSource(
    http: HttpClient,
    private val gson: Gson,
) : CatalogRemoteDataSource {

    private val http = http
    private val executor = HttpExecutor(http, gson)

    override fun listContent(type: ContentType?): List<CatalogItem> {
        val path = buildString {
            append("/catalog")
            if (type != null && type != ContentType.Unknown) {
                append("?type=")
                append(type.wire)
            }
        }
        val request = http.newRequest(path = path, method = "GET")
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, CatalogListDto::class.java)
                ?: throw ApiException.Server(null, "empty catalog response")
            body.items.orEmpty().map { it.toDomain() }
        }
    }

    override fun getContent(contentId: String): CatalogItem {
        val request = http.newRequest(path = "/catalog/$contentId", method = "GET")
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, CatalogContentDto::class.java)
                ?: throw ApiException.Server(null, "empty content response")
            dto.toDomain()
        }
    }

    override fun listFilms(token: String, status: FilmStatus?): List<AdminFilm> {
        val path = buildString {
            append("/admin/catalog/films")
            if (status != null && status != FilmStatus.Unknown) {
                append("?status=")
                append(status.wire)
            }
        }
        val request = http.newRequest(path = path, method = "GET", bearerToken = token)
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, AdminFilmListDto::class.java)
                ?: throw ApiException.Server(null, "empty film list response")
            body.items.orEmpty().map { it.toDomain() }
        }
    }

    override fun getFilm(token: String, filmId: String): AdminFilm {
        val request = http.newRequest(path = "/admin/catalog/films/$filmId", method = "GET", bearerToken = token)
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, AdminFilmDto::class.java)
                ?: throw ApiException.Server(null, "empty film response")
            dto.toDomain()
        }
    }

    override fun createFilm(token: String, draft: FilmDraft): AdminFilm {
        val request = http.newRequest(
            path = "/admin/catalog/films",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(draft.toRequest()),
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, AdminFilmDto::class.java)
                ?: throw ApiException.Server(null, "empty film response")
            dto.toDomain()
        }
    }

    override fun editFilm(token: String, filmId: String, draft: FilmDraft): AdminFilm {
        val request = http.newRequest(
            path = "/admin/catalog/films/$filmId",
            method = "PUT",
            bearerToken = token,
            jsonBody = gson.toJson(draft.toRequest()),
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, AdminFilmDto::class.java)
                ?: throw ApiException.Server(null, "empty film response")
            dto.toDomain()
        }
    }

    override fun publishFilm(token: String, filmId: String): AdminFilm =
        setStatus(token, filmId, "publish")

    override fun unpublishFilm(token: String, filmId: String): AdminFilm =
        setStatus(token, filmId, "unpublish")

    private fun setStatus(token: String, filmId: String, action: String): AdminFilm {
        val request = http.newRequest(
            path = "/admin/catalog/films/$filmId/$action",
            method = "POST",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val dto = gson.fromJson(text, AdminFilmDto::class.java)
                ?: throw ApiException.Server(null, "empty film response")
            dto.toDomain()
        }
    }

    private fun FilmDraft.toRequest() = FilmWriteRequestDto(
        title = title,
        description = description,
        poster = poster,
        releaseYear = releaseYear,
        durationMs = durationMs,
        videoSource = videoSource,
        licenseTermsVersionId = licenseTermsVersionId,
    )

    private fun CatalogContentDto.toDomain() = CatalogItem(
        id = id,
        type = ContentType.fromWire(type),
        title = title,
        description = description.orEmpty(),
        poster = poster,
        releaseYear = releaseYear,
        durationMs = durationMs,
    )

    private fun AdminFilmDto.toDomain() = AdminFilm(
        id = id,
        title = title,
        description = description.orEmpty(),
        poster = poster,
        releaseYear = releaseYear,
        durationMs = durationMs,
        status = FilmStatus.fromWire(status),
        videoSource = videoSource,
        licenseTermsVersionId = licenseTermsVersionId,
    )
}
