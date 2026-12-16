package com.vera.core.network.dto

import com.google.gson.annotations.SerializedName

/**
 * Wire DTOs for the backend media API (administrator uploads and delivery). They
 * mirror the exact JSON the Go backend sends (see backend/internal/media/httpapi).
 * This is the only place that knows the wire field names; the domain models are
 * mapped in the remote data source.
 *
 * The upload request is *not* a JSON DTO: the file bytes are the request body,
 * the metadata travels in the query string and headers, and the response is a
 * single asset object below.
 */

/** The stored asset, as returned by POST /admin/catalog/media. */
data class MediaAssetDto(
    @SerializedName("id") val id: String,
    @SerializedName("kind") val kind: String,
    @SerializedName("contentId") val contentId: String? = null,
    @SerializedName("originalFilename") val originalFilename: String,
    @SerializedName("contentType") val contentType: String,
    @SerializedName("sizeBytes") val sizeBytes: Long = 0,
    @SerializedName("createdAt") val createdAt: String? = null,
)
