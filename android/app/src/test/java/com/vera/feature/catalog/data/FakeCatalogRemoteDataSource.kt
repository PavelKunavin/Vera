package com.vera.feature.catalog.data

import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.ContentType
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus

/**
 * A scripted, in-memory [CatalogRemoteDataSource] for repository tests. It
 * records the token and arguments it was called with and can fail per operation.
 */
class FakeCatalogRemoteDataSource(
    var contentResult: List<CatalogItem> = emptyList(),
    var contentOneResult: CatalogItem = SAMPLE_ITEM,
    var filmsResult: List<AdminFilm> = emptyList(),
    var filmResult: AdminFilm = SAMPLE_FILM,
    var contentError: Throwable? = null,
    var contentOneError: Throwable? = null,
    var filmsError: Throwable? = null,
    var filmError: Throwable? = null,
) : CatalogRemoteDataSource {

    var lastToken: String? = null
        private set
    var lastType: ContentType? = null
        private set
    var lastStatus: FilmStatus? = null
        private set
    var lastFilmId: String? = null
        private set
    var lastDraft: FilmDraft? = null
        private set
    var publishCalls = 0
        private set
    var unpublishCalls = 0
        private set

    override fun listContent(type: ContentType?): List<CatalogItem> {
        lastType = type
        contentError?.let { throw it }
        return contentResult
    }

    override fun getContent(contentId: String): CatalogItem {
        contentOneError?.let { throw it }
        return contentOneResult
    }

    override fun listFilms(token: String, status: FilmStatus?): List<AdminFilm> {
        lastToken = token
        lastStatus = status
        filmsError?.let { throw it }
        return filmsResult
    }

    override fun getFilm(token: String, filmId: String): AdminFilm {
        lastToken = token
        lastFilmId = filmId
        filmError?.let { throw it }
        return filmResult
    }

    override fun createFilm(token: String, draft: FilmDraft): AdminFilm {
        lastToken = token
        lastDraft = draft
        filmError?.let { throw it }
        return filmResult
    }

    override fun editFilm(token: String, filmId: String, draft: FilmDraft): AdminFilm {
        lastToken = token
        lastFilmId = filmId
        lastDraft = draft
        filmError?.let { throw it }
        return filmResult
    }

    override fun publishFilm(token: String, filmId: String): AdminFilm {
        lastToken = token
        lastFilmId = filmId
        publishCalls++
        filmError?.let { throw it }
        return filmResult
    }

    override fun unpublishFilm(token: String, filmId: String): AdminFilm {
        lastToken = token
        lastFilmId = filmId
        unpublishCalls++
        filmError?.let { throw it }
        return filmResult
    }

    companion object {
        val SAMPLE_ITEM = CatalogItem(
            id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
            type = ContentType.Movie,
            title = "A Film",
            description = "A description",
            poster = null,
            releaseYear = 2020,
            durationMs = 5_400_000L,
        )

        val SAMPLE_FILM = AdminFilm(
            id = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
            title = "A Film",
            description = "A description",
            poster = null,
            releaseYear = 2020,
            durationMs = 5_400_000L,
            status = FilmStatus.Hidden,
            videoSource = "s3://bucket/key",
            licenseTermsVersionId = null,
        )
    }
}
