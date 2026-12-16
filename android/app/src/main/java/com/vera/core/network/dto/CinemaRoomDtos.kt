package com.vera.core.network.dto

import com.google.gson.annotations.SerializedName

/**
 * Wire DTOs for the backend cinema room API. They mirror the exact JSON the Go
 * backend sends (see backend/README.md and cinemaroom/httpapi). This is the only
 * place that knows the wire field names; the domain models are mapped in the
 * remote data source.
 */

/** A cinema room, as returned by POST /cinema-rooms and inside the list. */
data class CinemaRoomDto(
    @SerializedName("id") val id: String,
    @SerializedName("name") val name: String,
    @SerializedName("ownerId") val ownerId: String,
    @SerializedName("createdAt") val createdAt: String,
    @SerializedName("selectedContentId") val selectedContentId: String? = null,
    @SerializedName("selectionVersion") val selectionVersion: Long = 0,
    @SerializedName("selectedAt") val selectedAt: String? = null,
)

/** A room plus the caller's role, as returned by GET /cinema-rooms. */
data class CinemaRoomSummaryDto(
    @SerializedName("id") val id: String,
    @SerializedName("name") val name: String,
    @SerializedName("ownerId") val ownerId: String,
    @SerializedName("createdAt") val createdAt: String,
    @SerializedName("role") val role: String? = null,
    @SerializedName("selectedContentId") val selectedContentId: String? = null,
    @SerializedName("selectionVersion") val selectionVersion: Long = 0,
    @SerializedName("selectedAt") val selectedAt: String? = null,
)

/** Response of GET /cinema-rooms: `{"rooms":[...]}`. */
data class CinemaRoomsListDto(
    @SerializedName("rooms") val rooms: List<CinemaRoomSummaryDto>?,
)

/** A single member of a room, as returned by GET /cinema-rooms/{id}. */
data class RoomMemberDto(
    @SerializedName("accountId") val accountId: String,
    @SerializedName("role") val role: String? = null,
    @SerializedName("email") val email: String? = null,
    @SerializedName("joinedAt") val joinedAt: String? = null,
)

/** Response of GET /cinema-rooms/{id}: a room plus its members. */
data class CinemaRoomDetailsDto(
    @SerializedName("id") val id: String,
    @SerializedName("name") val name: String,
    @SerializedName("ownerId") val ownerId: String,
    @SerializedName("createdAt") val createdAt: String,
    @SerializedName("members") val members: List<RoomMemberDto>? = null,
    @SerializedName("selectedContentId") val selectedContentId: String? = null,
    @SerializedName("selectionVersion") val selectionVersion: Long = 0,
    @SerializedName("selectedAt") val selectedAt: String? = null,
)

/** Request body of POST /cinema-rooms. */
data class CreateRoomRequestDto(
    @SerializedName("name") val name: String,
)

/** Request body of PUT /cinema-rooms/{id}/film-manager. */
data class SetFilmManagerRequestDto(
    @SerializedName("accountId") val accountId: String,
)
