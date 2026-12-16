package com.vera.feature.cinemaroom.domain

/**
 * A member's role inside a cinema room, as defined by the backend (`cinemaroom`
 * module). [Unknown] exists only so an unrecognised future role from the server
 * does not crash parsing.
 */
enum class RoomRole(val wire: String) {
    /** The account that created the room. */
    Owner("owner"),

    /** A regular participant. */
    Member("member"),

    /**
     * A member the owner has delegated the right to choose the room's film to.
     * The delegation is narrow: a film manager may select or change the film
     * (while no session is active) but cannot assign roles, manage invites, or
     * start, end or control a viewing session.
     */
    FilmManager("film_manager"),

    /** An unrecognised role; the UI shows it without assuming privileges. */
    Unknown("");

    companion object {
        /** Maps a backend role string to a [RoomRole], defaulting to [Unknown]. */
        fun fromWire(value: String?): RoomRole =
            entries.firstOrNull { it.wire == value } ?: Unknown
    }

    /**
     * True when a member with this role may choose or change the room's film.
     * The owner always may; a film manager may while no session is active. A
     * regular member (or an unknown role) may not.
     */
    val canChooseFilm: Boolean
        get() = this == Owner || this == FilmManager
}

/**
 * The film currently selected in a room. The backend stores the selection on the
 * room itself and bumps [version] on every change (including clearing it), so a
 * client can tell a stale selection (from a delayed realtime event or a
 * reconnect) from the current one.
 */
data class RoomSelection(
    val contentId: String?,
    val version: Long,
    val selectedAt: String?,
) {
    companion object {
        /** The empty selection of a room that has never selected anything. */
        val None = RoomSelection(contentId = null, version = 0, selectedAt = null)
    }
}

/**
 * A cinema room plus the calling account's role, as returned by the room list
 * (`GET /cinema-rooms`). A cinema room is a durable space, not a viewing
 * session.
 */
data class CinemaRoomSummary(
    val id: String,
    val name: String,
    val ownerId: String,
    val createdAt: String,
    val role: RoomRole,
    val selection: RoomSelection = RoomSelection.None,
)

/** A single participant of a cinema room. */
data class RoomMember(
    val accountId: String,
    val role: RoomRole,
    val email: String? = null,
    val joinedAt: String?,
)

/** A cinema room together with its members, as returned by `GET /cinema-rooms/{id}`. */
data class CinemaRoomDetails(
    val id: String,
    val name: String,
    val ownerId: String,
    val createdAt: String,
    val members: List<RoomMember>,
    val selection: RoomSelection = RoomSelection.None,
)
