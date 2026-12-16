package com.vera.feature.cinemaroom.data

import com.google.gson.Gson
import com.vera.core.network.ApiException
import com.vera.core.network.HttpClient
import com.vera.core.network.HttpExecutor
import com.vera.core.network.dto.CinemaRoomDetailsDto
import com.vera.core.network.dto.CinemaRoomDto
import com.vera.core.network.dto.CinemaRoomSummaryDto
import com.vera.core.network.dto.CreateRoomRequestDto
import com.vera.core.network.dto.RoomMemberDto
import com.vera.core.network.dto.SetFilmManagerRequestDto
import com.vera.core.network.dto.SetSelectionRequestDto
import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRole
import com.vera.feature.cinemaroom.domain.RoomSelection

/**
 * The HTTP implementation of [CinemaRoomRemoteDataSource]. It maps transport
 * results into domain models or typed [ApiException]s.
 *
 * It reuses the existing shared [HttpClient] (same OkHttp instance and timeouts
 * as the auth feature) and [HttpExecutor], so status handling, response closing
 * and the no-retry policy are identical across features. It holds no token
 * state: the repository supplies the bearer token.
 */
class HttpCinemaRoomRemoteDataSource(
    http: HttpClient,
    private val gson: Gson,
) : CinemaRoomRemoteDataSource {

    private val http = http
    private val executor = HttpExecutor(http, gson)

    override fun listRooms(token: String): List<CinemaRoomSummary> {
        val request = http.newRequest(path = "/cinema-rooms", method = "GET", bearerToken = token)
        return executor.execute(request) { text ->
            val body = gson.fromJson(text, com.vera.core.network.dto.CinemaRoomsListDto::class.java)
                ?: throw ApiException.Server(null, "empty rooms response")
            body.rooms.orEmpty().map { it.toDomain() }
        }
    }

    override fun createRoom(token: String, name: String): CinemaRoomSummary {
        val request = http.newRequest(
            path = "/cinema-rooms",
            method = "POST",
            bearerToken = token,
            jsonBody = gson.toJson(CreateRoomRequestDto(name = name)),
        )
        return executor.execute(request) { text ->
            val room = gson.fromJson(text, CinemaRoomSummaryDto::class.java)
                ?: throw ApiException.Server(null, "empty room response")
            room.toDomain()
        }
    }

    override fun getRoom(token: String, roomId: String): CinemaRoomDetails {
        val request = http.newRequest(
            path = "/cinema-rooms/$roomId",
            method = "GET",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val details = gson.fromJson(text, CinemaRoomDetailsDto::class.java)
                ?: throw ApiException.Server(null, "empty room details response")
            details.toDomain()
        }
    }

    override fun setSelection(token: String, roomId: String, contentId: String?): RoomSelection {
        val request = http.newRequest(
            path = "/cinema-rooms/$roomId/selection",
            method = "PUT",
            bearerToken = token,
            jsonBody = gson.toJson(SetSelectionRequestDto(contentId = contentId)),
        )
        return executor.execute(request) { text ->
            val room = gson.fromJson(text, CinemaRoomDto::class.java)
                ?: throw ApiException.Server(null, "empty selection response")
            room.toSelection()
        }
    }

    override fun setFilmManager(token: String, roomId: String, accountId: String): RoomMember {
        val request = http.newRequest(
            path = "/cinema-rooms/$roomId/film-manager",
            method = "PUT",
            bearerToken = token,
            jsonBody = gson.toJson(SetFilmManagerRequestDto(accountId = accountId)),
        )
        return executor.execute(request) { text ->
            val member = gson.fromJson(text, RoomMemberDto::class.java)
                ?: throw ApiException.Server(null, "empty film manager response")
            member.toDomain()
        }
    }

    override fun revokeFilmManager(token: String, roomId: String, accountId: String): RoomMember {
        val request = http.newRequest(
            path = "/cinema-rooms/$roomId/film-manager/$accountId",
            method = "DELETE",
            bearerToken = token,
        )
        return executor.execute(request) { text ->
            val member = gson.fromJson(text, RoomMemberDto::class.java)
                ?: throw ApiException.Server(null, "empty film manager response")
            member.toDomain()
        }
    }

    private fun RoomMemberDto.toDomain() = RoomMember(
        accountId = accountId,
        role = RoomRole.fromWire(role),
        email = email,
        joinedAt = joinedAt,
    )

    private fun CinemaRoomSummaryDto.toDomain() = CinemaRoomSummary(
        id = id,
        name = name,
        ownerId = ownerId,
        createdAt = createdAt,
        role = RoomRole.fromWire(role),
        selection = toSelection(),
    )

    private fun CinemaRoomSummaryDto.toSelection() =
        RoomSelection(contentId = selectedContentId, version = selectionVersion, selectedAt = selectedAt)

    private fun CinemaRoomDto.toSelection() =
        RoomSelection(contentId = selectedContentId, version = selectionVersion, selectedAt = selectedAt)

    private fun CinemaRoomDetailsDto.toDomain() = CinemaRoomDetails(
        id = id,
        name = name,
        ownerId = ownerId,
        createdAt = createdAt,
        members = members.orEmpty().map { it.toDomain() },
        selection = RoomSelection(contentId = selectedContentId, version = selectionVersion, selectedAt = selectedAt),
    )
}
