package com.vera.feature.catalog.data

import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.ContentType
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus

/**
 * The remote catalog operations the repositories need. It is an interface so the
 * repositories' token and error-mapping logic can be unit-tested on the JVM with
 * a fake, without HTTP. The concrete implementation lives in
 * [HttpCatalogRemoteDataSource].
 *
 * The public reads take no token (the backend catalog read API is public); the
 * administrative operations take the bearer token the repository supplies.
 */
interface CatalogRemoteDataSource {

    /** GET /catalog with the given optional type filter. */
    fun listContent(type: ContentType?): List<CatalogItem>

    /** GET /catalog/{contentId}. */
    fun getContent(contentId: String): CatalogItem

    /** GET /admin/catalog/films with the given optional status filter. */
    fun listFilms(token: String, status: FilmStatus?): List<AdminFilm>

    /** GET /admin/catalog/films/{filmId}. */
    fun getFilm(token: String, filmId: String): AdminFilm

    /** POST /admin/catalog/films. */
    fun createFilm(token: String, draft: FilmDraft): AdminFilm

    /** PUT /admin/catalog/films/{filmId}. */
    fun editFilm(token: String, filmId: String, draft: FilmDraft): AdminFilm

    /** POST /admin/catalog/films/{filmId}/publish. */
    fun publishFilm(token: String, filmId: String): AdminFilm

    /** POST /admin/catalog/films/{filmId}/unpublish. */
    fun unpublishFilm(token: String, filmId: String): AdminFilm
}
