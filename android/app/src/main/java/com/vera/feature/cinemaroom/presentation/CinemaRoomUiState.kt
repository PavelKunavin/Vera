package com.vera.feature.cinemaroom.presentation

import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.CinemaRoomSummary
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRole
import com.vera.feature.cinemaroom.domain.RoomSelection

/**
 * The single immutable state that drives the cinema room feature. It doubles as
 * the feature's navigation: exactly one destination is active at a time, and each
 * destination carries only the data it needs. The ViewModel owns the only
 * instance; Compose observes it as a StateFlow.
 */
sealed interface CinemaRoomUiState {

    /** The main screen: the signed-in account's rooms. */
    data class RoomList(
        val rooms: List<CinemaRoomSummary> = emptyList(),
        val isLoading: Boolean = false,
        val error: CinemaRoomError? = null,
    ) : CinemaRoomUiState {
        /** True once a successful load produced an empty list. */
        val isEmpty: Boolean get() = !isLoading && error == null && rooms.isEmpty()
    }

    /** The create-a-room form. */
    data class Creating(
        val name: String = "",
        val isSubmitting: Boolean = false,
        val error: CinemaRoomError? = null,
    ) : CinemaRoomUiState {
        /** A room name is required; the backend also rejects names over 100 chars. */
        val canSubmit: Boolean get() = name.isNotBlank() && !isSubmitting
    }

    /**
     * A specific room and its members, plus its current film selection.
     *
     * [selection] starts from [details] and is then reconciled with realtime
     * updates by version, so a delayed event can never overwrite a newer state.
     * [isPicking] opens the catalog picker over the room (only the owner sees the
     * affordance); [isSettingSelection] guards the in-flight selection call.
     */
    data class RoomDetailsState(
        val roomId: String,
        val details: CinemaRoomDetails? = null,
        val isLoading: Boolean = false,
        val error: CinemaRoomError? = null,
        val selection: RoomSelection = RoomSelection.None,
        /**
         * The selected film's title, resolved from the public catalog. It is null
         * until the lookup succeeds (or forever, when no catalog is wired), in
         * which case the screen falls back to the opaque content id.
         */
        val selectionTitle: String? = null,
        val currentUserId: String = "",
        val isPicking: Boolean = false,
        val isSettingSelection: Boolean = false,
        val selectionError: CinemaRoomError? = null,
        /**
         * True while the owner is choosing which member to delegate to (the
         * film-manager picker sheet is open).
         */
        val isPickingFilmManager: Boolean = false,
        /** Guards the in-flight film-manager assign/revoke call. */
        val isManagingFilmManager: Boolean = false,
        /** The outcome of the last film-manager assign/revoke attempt. */
        val filmManagerError: CinemaRoomError? = null,
    ) : CinemaRoomUiState {

        /**
         * True when the signed-in account may choose or change the room's film.
         *
         * The right is decided by the caller's role, not merely by ownership: the
         * owner always may, and a film manager the owner delegated to may as well.
         * The role is read from the member list (the owner is always a member, so
         * a missing entry falls back to the ownership check, which also keeps the
         * screen usable if a member list has not loaded yet).
         */
        val canSelect: Boolean
            get() {
                val details = details ?: return false
                val role = details.members.firstOrNull { it.accountId == currentUserId }?.role
                return role?.canChooseFilm == true || details.ownerId == currentUserId
            }

        /** True when the owner has already chosen a film. */
        val hasSelection: Boolean get() = selection.contentId != null

        /**
         * True only for the room owner. Delegating the film-manager role is an
         * owner-only right; a film manager can never assign or revoke one. The
         * backend enforces the same rule, so this only decides whether the
         * controls are offered.
         */
        val canManageFilmManager: Boolean
            get() = details?.ownerId == currentUserId

        /** The member who currently holds the film-manager role, if any. */
        val filmManager: RoomMember?
            get() = details?.members?.firstOrNull { it.role == RoomRole.FilmManager }

        /**
         * The members the owner may delegate to: every member except the owner
         * (who always keeps control) and the current film manager (who already
         * holds the role). The backend refuses the same targets, so this list
         * only mirrors that rule for the picker.
         */
        val assignableMembers: List<RoomMember>
            get() {
                val details = details ?: return emptyList()
                return details.members.filter {
                    it.accountId != details.ownerId && it.role != RoomRole.FilmManager
                }
            }
    }
}
