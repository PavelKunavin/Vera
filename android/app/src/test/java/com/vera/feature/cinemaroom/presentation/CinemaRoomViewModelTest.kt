package com.vera.feature.cinemaroom.presentation

import com.vera.feature.cinemaroom.domain.CinemaRoomDetails
import com.vera.feature.cinemaroom.domain.CinemaRoomError
import com.vera.feature.cinemaroom.domain.CinemaRoomResult
import com.vera.feature.cinemaroom.domain.RoomRealtimeSignal
import com.vera.feature.cinemaroom.domain.RoomMember
import com.vera.feature.cinemaroom.domain.RoomRole
import com.vera.feature.cinemaroom.domain.RoomSelection
import com.vera.feature.cinemaroom.domain.RoomSelectionUpdate
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/**
 * JVM unit tests for the cinema room state machine. They use the real ViewModel
 * with a fake repository, so no Android framework or network is involved.
 */
@OptIn(ExperimentalCoroutinesApi::class)
class CinemaRoomViewModelTest {

    private val dispatcher = StandardTestDispatcher()

    @Before
    fun setUp() {
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    private fun vm(
        repo: FakeCinemaRoomRepository = FakeCinemaRoomRepository(),
    ): Pair<CinemaRoomViewModel, FakeCinemaRoomRepository> =
        CinemaRoomViewModel(repo) to repo

    // 1. Loading the room list.
    @Test
    fun `loadRooms shows the rooms from the repository`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            listResult = CinemaRoomResult.Success(listOf(FakeCinemaRoomRepository.SAMPLE_SUMMARY)),
        )
        val (vm, _) = vm(repo)

        vm.loadRooms()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomList
        assertEquals(1, state.rooms.size)
        assertEquals("Cozy Cinema", state.rooms.first().name)
        assertFalse(state.isLoading)
        assertNull(state.error)
    }

    // 2. Empty list.
    @Test
    fun `empty list is exposed as the empty state`() = runTest(dispatcher) {
        val (vm, _) = vm(FakeCinemaRoomRepository(listResult = CinemaRoomResult.Success(emptyList())))

        vm.loadRooms()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomList
        assertTrue(state.isEmpty)
        assertTrue(state.rooms.isEmpty())
    }

    // 3. Load error.
    @Test
    fun `load error is exposed without leaking server internals`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            listResult = CinemaRoomResult.Failure(CinemaRoomError.Server),
        )
        val (vm, _) = vm(repo)

        vm.loadRooms()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomList
        assertEquals(CinemaRoomError.Server, state.error)
        assertFalse(state.isLoading)
        assertTrue(state.rooms.isEmpty())
    }

    // 4. Retry after error.
    @Test
    fun `retry after an error reloads the list`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            listResult = CinemaRoomResult.Failure(CinemaRoomError.Network),
        )
        val (vm, _) = vm(repo)

        vm.loadRooms()
        advanceUntilIdle()
        assertEquals(CinemaRoomError.Network, (vm.uiState.value as CinemaRoomUiState.RoomList).error)

        // The backend recovers, the user taps "Try again".
        repo.listResult = CinemaRoomResult.Success(listOf(FakeCinemaRoomRepository.SAMPLE_SUMMARY))
        vm.loadRooms()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomList
        assertNull(state.error)
        assertEquals(1, state.rooms.size)
        assertEquals(2, repo.listCalls)
    }

    // 5. Successful creation opens the created room and does not duplicate submits.
    @Test
    fun `successful create opens the created room`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            createResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_SUMMARY),
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.startCreate()
        vm.onNameChanged("Cozy Cinema")
        vm.submitCreate()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(FakeCinemaRoomRepository.SAMPLE_SUMMARY.id, state.roomId)
        assertEquals("Cozy Cinema", state.details?.name)
        assertEquals(1, repo.createCalls)
        assertEquals("Cozy Cinema", repo.lastCreatedName)
    }

    // 6. Creation error keeps the form with a message.
    @Test
    fun `create error keeps the form and shows the error`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            createResult = CinemaRoomResult.Failure(CinemaRoomError.Validation("invalid_name", "bad")),
        )
        val (vm, _) = vm(repo)

        vm.startCreate()
        vm.onNameChanged("")
        // Blank names cannot be submitted at all, so use a non-blank name and a
        // backend rejection to exercise the error path.
        vm.onNameChanged("Bad")
        vm.submitCreate()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.Creating
        assertEquals(CinemaRoomError.Validation("invalid_name", "bad"), state.error)
        assertFalse(state.isSubmitting)
        assertEquals("Bad", state.name)
    }

    // 7. Protection against repeated submission.
    @Test
    fun `create cannot be submitted twice while in flight`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            createResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_SUMMARY),
        )
        val (vm, _) = vm(repo)

        vm.startCreate()
        vm.onNameChanged("Room")
        vm.submitCreate()
        // Second tap before the first request completes (nothing advanced yet).
        vm.submitCreate()
        advanceUntilIdle()

        assertEquals(1, repo.createCalls)
    }

    @Test
    fun `blank name cannot be submitted`() = runTest(dispatcher) {
        val (vm, repo) = vm()

        vm.startCreate()
        vm.onNameChanged("   ")
        vm.submitCreate()
        advanceUntilIdle()

        assertEquals(0, repo.createCalls)
    }

    // 8. Room details loading.
    @Test
    fun `openRoom loads details`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, state.roomId)
        assertEquals("Cozy Cinema", state.details?.name)
        assertNull(state.error)
    }

    @Test
    fun `openRoom error is shown`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Failure(CinemaRoomError.NotFound),
        )
        val (vm, _) = vm(repo)

        vm.openRoom("missing")
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(CinemaRoomError.NotFound, state.error)
        assertNull(state.details)
    }

    // 9. Members are exposed by the details state.
    @Test
    fun `room details expose the members`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id)
        advanceUntilIdle()

        val members = (vm.uiState.value as CinemaRoomUiState.RoomDetailsState).details!!.members
        assertEquals(1, members.size)
        assertEquals(FakeCinemaRoomRepository.OWNER_ID, members.first().accountId)
        assertEquals(RoomRole.Owner, members.first().role)
    }

    // 10. Missing authorization surfaces as an expired session, not a crash.
    @Test
    fun `missing session on load marks the session expired`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            listResult = CinemaRoomResult.Failure(CinemaRoomError.NoSession),
        )
        val (vm, _) = vm(repo)

        vm.loadRooms()
        advanceUntilIdle()

        assertTrue(vm.sessionExpired.value)
    }

    @Test
    fun `rejected session on load marks the session expired`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            listResult = CinemaRoomResult.Failure(CinemaRoomError.Unauthorized),
        )
        val (vm, _) = vm(repo)

        vm.loadRooms()
        advanceUntilIdle()

        assertTrue(vm.sessionExpired.value)
    }

    @Test
    fun `backToList reloads the list`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
            listResult = CinemaRoomResult.Success(listOf(FakeCinemaRoomRepository.SAMPLE_SUMMARY)),
        )
        val (vm, _) = vm(repo)

        vm.openRoom("r")
        advanceUntilIdle()
        vm.backToList()
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomList
        assertEquals(1, state.rooms.size)
        assertEquals(1, repo.listCalls)
    }

    // 11. The owner's selection is applied and its version recorded.
    @Test
    fun `selectContent applies the returned selection`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
            setSelectionResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_SELECTION),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(FakeCinemaRoomRepository.CONTENT_ID, state.selection.contentId)
        assertEquals(1L, state.selection.version)
        assertEquals(1, repo.setSelectionCalls)
    }

    @Test
    fun `clearing the selection passes null`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.selectContent(null)
        advanceUntilIdle()

        assertTrue(repo.lastSelectionContentIdSet)
        assertNull(repo.lastSelectionContentId)
    }

    @Test
    fun `a non-owner cannot select content`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, "someone-else")
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        assertEquals(0, repo.setSelectionCalls)
    }

    @Test
    fun `a film manager can select content`() = runTest(dispatcher) {
        val managerId = "33333333-3333-3333-3333-333333333333"
        val details = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
            members = listOf(
                RoomMember(
                    accountId = FakeCinemaRoomRepository.OWNER_ID,
                    role = RoomRole.Owner,
                    joinedAt = "2026-01-01T00:00:00Z",
                ),
                RoomMember(
                    accountId = managerId,
                    role = RoomRole.FilmManager,
                    joinedAt = "2026-01-02T00:00:00Z",
                ),
            ),
        )
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(details),
            setSelectionResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_SELECTION),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, managerId)
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        assertEquals(1, repo.setSelectionCalls)
        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(FakeCinemaRoomRepository.CONTENT_ID, state.selection.contentId)
    }

    @Test
    fun `a plain member cannot select content`() = runTest(dispatcher) {
        val memberId = "33333333-3333-3333-3333-333333333333"
        val details = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
            members = listOf(
                RoomMember(
                    accountId = FakeCinemaRoomRepository.OWNER_ID,
                    role = RoomRole.Owner,
                    joinedAt = "2026-01-01T00:00:00Z",
                ),
                RoomMember(
                    accountId = memberId,
                    role = RoomRole.Member,
                    joinedAt = "2026-01-02T00:00:00Z",
                ),
            ),
        )
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, memberId)
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        assertEquals(0, repo.setSelectionCalls)
    }

    @Test
    fun `a successful selection clears a previous error`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
            setSelectionResult = CinemaRoomResult.Failure(
                CinemaRoomError.Validation(code = "session_active", message = "busy"),
            ),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        // The refusal is surfaced truthfully.
        var state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("session_active", (state.selectionError as CinemaRoomError.Validation).code)

        // A later success clears the stale error rather than leaving it on screen.
        repo.setSelectionResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_SELECTION)
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertNull(state.selectionError)
    }

    @Test
    fun `a selection failure is surfaced on the room`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
            setSelectionResult = CinemaRoomResult.Failure(CinemaRoomError.Forbidden),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.selectContent(FakeCinemaRoomRepository.CONTENT_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(CinemaRoomError.Forbidden, state.selectionError)
        assertFalse(state.isSettingSelection)
    }

    // 12. A realtime selection update with a newer version is applied.
    @Test
    fun `a newer realtime selection is applied`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        repo.signals.emit(
            RoomRealtimeSignal.Selection(
                RoomSelectionUpdate(contentId = "content-rt", version = 5, selectedAt = null),
            ),
        )
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("content-rt", state.selection.contentId)
        assertEquals(5L, state.selection.version)
    }

    @Test
    fun `a stale realtime selection is ignored`() = runTest(dispatcher) {
        val detailsWithSelection = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
            selection = RoomSelection(contentId = "newer", version = 7, selectedAt = null),
        )
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(detailsWithSelection))
        val (vm, _) = vm(repo)

        vm.openRoom(detailsWithSelection.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        repo.signals.emit(
            RoomRealtimeSignal.Selection(RoomSelectionUpdate(contentId = "older", version = 3, selectedAt = null)),
        )
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("newer", state.selection.contentId)
        assertEquals(7L, state.selection.version)
    }

    @Test
    fun `reconnecting refetches the room`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        val beforeConnect = repo.getCalls

        repo.signals.emit(RoomRealtimeSignal.Connected)
        advanceUntilIdle()

        assertTrue(repo.getCalls > beforeConnect)
    }

    // 20. Film title resolution (defect: the room showed only an opaque id).

    @Test
    fun `the selected film title is resolved from the catalog`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(
                FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(selection = FakeCinemaRoomRepository.SAMPLE_SELECTION),
            ),
        )
        val catalog = FakeCatalogRepository(title = "The Resolved Film")
        val vm = CinemaRoomViewModel(repo, catalog)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("The Resolved Film", state.selectionTitle)
    }

    @Test
    fun `a catalog failure leaves the title unresolved without breaking the room`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(
                FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(selection = FakeCinemaRoomRepository.SAMPLE_SELECTION),
            ),
        )
        val catalog = FakeCatalogRepository(fail = true)
        val vm = CinemaRoomViewModel(repo, catalog)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertNull(state.selectionTitle)
        // The room itself still loaded.
        assertEquals(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, state.details?.id)
    }

    @Test
    fun `a new selection resolves the new title`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_DETAILS),
            setSelectionResult = CinemaRoomResult.Success(
                RoomSelection(contentId = "other-content", version = 5, selectedAt = "2026-01-03T00:00:00Z"),
            ),
        )
        val catalog = FakeCatalogRepository(title = "Newly Selected")
        val vm = CinemaRoomViewModel(repo, catalog)
        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        vm.selectContent("other-content")
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("Newly Selected", state.selectionTitle)
    }

    // 21. Film-manager delegation controls.

    /** A room with the owner plus another regular member. */
    private fun roomWithMember(): CinemaRoomDetails = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
        members = listOf(
            RoomMember(
                accountId = FakeCinemaRoomRepository.OWNER_ID,
                role = RoomRole.Owner,
                joinedAt = "2026-01-01T00:00:00Z",
            ),
            RoomMember(
                accountId = FakeCinemaRoomRepository.OTHER_MEMBER_ID,
                role = RoomRole.Member,
                email = "member@test.ru",
                joinedAt = "2026-01-02T00:00:00Z",
            ),
        ),
    )

    @Test
    fun `the owner may manage the film manager`() = runTest(dispatcher) {
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(roomWithMember()),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(FakeCinemaRoomRepository.SAMPLE_DETAILS.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertTrue(state.canManageFilmManager)
        assertEquals(1, state.assignableMembers.size)
        assertEquals(FakeCinemaRoomRepository.OTHER_MEMBER_ID, state.assignableMembers.first().accountId)
    }

    @Test
    fun `a film manager may not manage the film manager`() = runTest(dispatcher) {
        val managerId = FakeCinemaRoomRepository.OTHER_MEMBER_ID
        val details = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
            members = listOf(
                RoomMember(accountId = FakeCinemaRoomRepository.OWNER_ID, role = RoomRole.Owner, joinedAt = null),
                RoomMember(accountId = managerId, role = RoomRole.FilmManager, joinedAt = null),
            ),
        )
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, managerId)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertFalse(state.canManageFilmManager)
        // A film manager is not an assignable target either.
        assertTrue(state.assignableMembers.none { it.accountId == managerId })
    }

    @Test
    fun `assignFilmManager delegates on the backend and refreshes the room`() = runTest(dispatcher) {
        val before = roomWithMember()
        val after = before.copy(
            members = listOf(
                RoomMember(accountId = FakeCinemaRoomRepository.OWNER_ID, role = RoomRole.Owner, joinedAt = null),
                RoomMember(accountId = FakeCinemaRoomRepository.OTHER_MEMBER_ID, role = RoomRole.FilmManager, joinedAt = null),
            ),
        )
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(before))
        val (vm, _) = vm(repo)

        vm.openRoom(before.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        // The re-fetch after the delegation returns the new role.
        repo.getResult = CinemaRoomResult.Success(after)
        vm.assignFilmManager(FakeCinemaRoomRepository.OTHER_MEMBER_ID)
        advanceUntilIdle()

        assertEquals(1, repo.setFilmManagerCalls)
        assertEquals(FakeCinemaRoomRepository.OTHER_MEMBER_ID, repo.lastFilmManagerAccountId)
        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals(RoomRole.FilmManager, state.filmManager?.role)
        assertEquals(FakeCinemaRoomRepository.OTHER_MEMBER_ID, state.filmManager?.accountId)
        assertFalse(state.isManagingFilmManager)
        assertNull(state.filmManagerError)
    }

    @Test
    fun `revokeFilmManager restores the member and refreshes the room`() = runTest(dispatcher) {
        val before = roomWithMember().copy(
            members = listOf(
                RoomMember(accountId = FakeCinemaRoomRepository.OWNER_ID, role = RoomRole.Owner, joinedAt = null),
                RoomMember(accountId = FakeCinemaRoomRepository.OTHER_MEMBER_ID, role = RoomRole.FilmManager, joinedAt = null),
            ),
        )
        val after = roomWithMember()
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(before))
        val (vm, _) = vm(repo)

        vm.openRoom(before.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        assertEquals(FakeCinemaRoomRepository.OTHER_MEMBER_ID, (vm.uiState.value as CinemaRoomUiState.RoomDetailsState).filmManager?.accountId)

        repo.getResult = CinemaRoomResult.Success(after)
        vm.revokeFilmManager(FakeCinemaRoomRepository.OTHER_MEMBER_ID)
        advanceUntilIdle()

        assertEquals(1, repo.revokeFilmManagerCalls)
        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertNull(state.filmManager)
        assertNull(state.filmManagerError)
    }

    @Test
    fun `a film manager cannot assign another film manager`() = runTest(dispatcher) {
        val managerId = FakeCinemaRoomRepository.OTHER_MEMBER_ID
        val details = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(
            members = listOf(
                RoomMember(accountId = FakeCinemaRoomRepository.OWNER_ID, role = RoomRole.Owner, joinedAt = null),
                RoomMember(accountId = managerId, role = RoomRole.FilmManager, joinedAt = null),
            ),
        )
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, managerId)
        advanceUntilIdle()
        vm.startPickingFilmManager()
        advanceUntilIdle()

        // Neither the picker nor a direct call is allowed for a non-owner.
        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertFalse(state.isPickingFilmManager)
        vm.assignFilmManager(FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        assertEquals(0, repo.setFilmManagerCalls)
    }

    @Test
    fun `a plain member cannot assign a film manager`() = runTest(dispatcher) {
        val memberId = FakeCinemaRoomRepository.OTHER_MEMBER_ID
        val details = roomWithMember()
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, memberId)
        advanceUntilIdle()
        vm.assignFilmManager(FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        assertEquals(0, repo.setFilmManagerCalls)
    }

    @Test
    fun `a failed assignment is surfaced truthfully`() = runTest(dispatcher) {
        val details = roomWithMember()
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(details),
            setFilmManagerResult = CinemaRoomResult.Failure(
                CinemaRoomError.Validation(code = "not_delegatable", message = "owner cannot be delegated"),
            ),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.assignFilmManager(FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertEquals("not_delegatable", (state.filmManagerError as CinemaRoomError.Validation).code)
        assertEquals(
            "That member cannot be assigned as the film manager.",
            state.filmManagerError.toUserMessage(),
        )
        assertFalse(state.isManagingFilmManager)
    }

    @Test
    fun `a successful assignment clears a previous error`() = runTest(dispatcher) {
        val before = roomWithMember()
        val after = before.copy(
            members = listOf(
                RoomMember(accountId = FakeCinemaRoomRepository.OWNER_ID, role = RoomRole.Owner, joinedAt = null),
                RoomMember(accountId = FakeCinemaRoomRepository.OTHER_MEMBER_ID, role = RoomRole.FilmManager, joinedAt = null),
            ),
        )
        val repo = FakeCinemaRoomRepository(
            getResult = CinemaRoomResult.Success(before),
            setFilmManagerResult = CinemaRoomResult.Failure(CinemaRoomError.Forbidden),
        )
        val (vm, _) = vm(repo)

        vm.openRoom(before.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()
        vm.assignFilmManager(FakeCinemaRoomRepository.OTHER_MEMBER_ID)
        advanceUntilIdle()
        assertEquals(CinemaRoomError.Forbidden, (vm.uiState.value as CinemaRoomUiState.RoomDetailsState).filmManagerError)

        repo.setFilmManagerResult = CinemaRoomResult.Success(FakeCinemaRoomRepository.SAMPLE_MEMBER)
        repo.getResult = CinemaRoomResult.Success(after)
        vm.assignFilmManager(FakeCinemaRoomRepository.OTHER_MEMBER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertNull(state.filmManagerError)
        assertFalse(state.isManagingFilmManager)
    }

    @Test
    fun `opening and cancelling the film-manager picker toggles the state`() = runTest(dispatcher) {
        val details = roomWithMember()
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        vm.startPickingFilmManager()
        assertTrue((vm.uiState.value as CinemaRoomUiState.RoomDetailsState).isPickingFilmManager)

        vm.cancelPickingFilmManager()
        assertFalse((vm.uiState.value as CinemaRoomUiState.RoomDetailsState).isPickingFilmManager)
    }

    @Test
    fun `a member list without the owner falls back to the ownership check`() = runTest(dispatcher) {
        // The owner is always a member, but a not-yet-loaded/partial list must
        // still let the owner manage: the check also consults ownerId.
        val details = FakeCinemaRoomRepository.SAMPLE_DETAILS.copy(members = emptyList())
        val repo = FakeCinemaRoomRepository(getResult = CinemaRoomResult.Success(details))
        val (vm, _) = vm(repo)

        vm.openRoom(details.id, FakeCinemaRoomRepository.OWNER_ID)
        advanceUntilIdle()

        val state = vm.uiState.value as CinemaRoomUiState.RoomDetailsState
        assertTrue(state.canManageFilmManager)
        assertTrue(state.assignableMembers.isEmpty())
    }
}

/** A minimal [com.vera.feature.catalog.domain.CatalogRepository] fake for title resolution. */
private class FakeCatalogRepository(
    private val title: String = "A Film",
    private val fail: Boolean = false,
) : com.vera.feature.catalog.domain.CatalogRepository {
    override suspend fun listContent(
        type: com.vera.feature.catalog.domain.ContentType?,
    ): com.vera.feature.catalog.domain.CatalogResult<List<com.vera.feature.catalog.domain.CatalogItem>> =
        com.vera.feature.catalog.domain.CatalogResult.Success(emptyList())

    override suspend fun getContent(
        contentId: String,
    ): com.vera.feature.catalog.domain.CatalogResult<com.vera.feature.catalog.domain.CatalogItem> =
        if (fail) {
            com.vera.feature.catalog.domain.CatalogResult.Failure(
                com.vera.feature.catalog.domain.CatalogError.Server,
            )
        } else {
            com.vera.feature.catalog.domain.CatalogResult.Success(
                com.vera.feature.catalog.domain.CatalogItem(
                    id = contentId,
                    type = com.vera.feature.catalog.domain.ContentType.Movie,
                    title = title,
                    description = "",
                    poster = null,
                    releaseYear = null,
                    durationMs = null,
                ),
            )
        }
}
