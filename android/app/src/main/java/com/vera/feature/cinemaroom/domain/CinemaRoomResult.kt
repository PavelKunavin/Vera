package com.vera.feature.cinemaroom.domain

/** Outcome of a cinema room operation. */
sealed interface CinemaRoomResult<out T> {

    /** The operation succeeded and [value] is the result. */
    data class Success<T>(val value: T) : CinemaRoomResult<T>

    /** The operation failed; [error] describes why. */
    data class Failure(val error: CinemaRoomError) : CinemaRoomResult<Nothing>
}
