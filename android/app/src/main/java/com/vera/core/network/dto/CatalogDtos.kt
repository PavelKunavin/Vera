package com.vera.core.network.dto

import com.google.gson.annotations.SerializedName

/**
 * Wire DTOs for the backend catalog API (public reads and the administrative
 * film-management operations). They mirror the exact JSON the Go backend sends
 * (see backend/README.md and catalog/httpapi). This is the only place that knows
 * the wire field names; the domain models are mapped in the remote data source.
 */

/** A catalog entry, as returned by GET /catalog and GET /catalog/{id}. */
data class CatalogContentDto(
    @SerializedName("id") val id: String,
    @SerializedName("type") val type: String,
    @SerializedName("title") val title: String,
    @SerializedName("description") val description: String? = null,
    @SerializedName("poster") val poster: String? = null,
    @SerializedName("releaseYear") val releaseYear: Int? = null,
    @SerializedName("durationMs") val durationMs: Long? = null,
    @SerializedName("status") val status: String? = null,
    @SerializedName("createdAt") val createdAt: String? = null,
)

/** Response of GET /catalog: `{"items":[...],"limit":..,"offset":..}`. */
data class CatalogListDto(
    @SerializedName("items") val items: List<CatalogContentDto>? = null,
    @SerializedName("limit") val limit: Int = 0,
    @SerializedName("offset") val offset: Int = 0,
)

/**
 * An administrative film, as returned by the /admin/catalog/films endpoints. It
 * is the public content plus the video-source reference and the licence-terms
 * binding, which are never part of the public catalog.
 */
data class AdminFilmDto(
    @SerializedName("id") val id: String,
    @SerializedName("type") val type: String,
    @SerializedName("title") val title: String,
    @SerializedName("description") val description: String? = null,
    @SerializedName("poster") val poster: String? = null,
    @SerializedName("releaseYear") val releaseYear: Int? = null,
    @SerializedName("durationMs") val durationMs: Long? = null,
    @SerializedName("status") val status: String? = null,
    @SerializedName("createdAt") val createdAt: String? = null,
    @SerializedName("videoSource") val videoSource: String? = null,
    @SerializedName("licenseTermsVersionId") val licenseTermsVersionId: String? = null,
)

/** Response of GET /admin/catalog/films. */
data class AdminFilmListDto(
    @SerializedName("items") val items: List<AdminFilmDto>? = null,
    @SerializedName("limit") val limit: Int = 0,
    @SerializedName("offset") val offset: Int = 0,
)

/**
 * Request body of POST/PUT /admin/catalog/films. Every optional field is sent as
 * a JSON value (or null) so the server's PUT semantics
 * (replace the optional fields it is given) are explicit.
 */
data class FilmWriteRequestDto(
    @SerializedName("title") val title: String,
    @SerializedName("description") val description: String? = null,
    @SerializedName("poster") val poster: String? = null,
    @SerializedName("releaseYear") val releaseYear: Int? = null,
    @SerializedName("durationMs") val durationMs: Long? = null,
    @SerializedName("videoSource") val videoSource: String? = null,
    @SerializedName("licenseTermsVersionId") val licenseTermsVersionId: String? = null,
)

/** Request body of PUT /cinema-rooms/{room_id}/selection. Null clears it. */
data class SetSelectionRequestDto(
    @SerializedName("contentId") val contentId: String?,
)
