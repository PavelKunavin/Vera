package com.vera.feature.catalog.domain

/**
 * The administrative catalog contract. Every operation requires an
 * administrator session on the backend; the data layer supplies the bearer
 * token, and the presentation layer only offers these actions to an account
 * whose role is admin.
 */
interface AdminCatalogRepository {

    /** Lists films for administrators, including hidden ones. */
    suspend fun listFilms(status: FilmStatus? = null): CatalogResult<List<AdminFilm>>

    /** Loads one film, including a hidden one. */
    suspend fun getFilm(filmId: String): CatalogResult<AdminFilm>

    /** Creates a hidden film; it is not published until [publishFilm]. */
    suspend fun createFilm(draft: FilmDraft): CatalogResult<AdminFilm>

    /** Replaces a film's editable fields (status is unchanged). */
    suspend fun editFilm(filmId: String, draft: FilmDraft): CatalogResult<AdminFilm>

    /** Publishes a film so it appears in the public catalog. */
    suspend fun publishFilm(filmId: String): CatalogResult<AdminFilm>

    /** Unpublishes a film so it disappears from the public catalog. */
    suspend fun unpublishFilm(filmId: String): CatalogResult<AdminFilm>
}
