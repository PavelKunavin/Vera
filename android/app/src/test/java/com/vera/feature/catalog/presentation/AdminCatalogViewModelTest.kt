package com.vera.feature.catalog.presentation

import com.vera.feature.catalog.domain.AdminCatalogRepository
import com.vera.feature.catalog.domain.AdminFilm
import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.FilmDraft
import com.vera.feature.catalog.domain.FilmStatus
import com.vera.feature.catalog.domain.MediaAsset
import com.vera.feature.catalog.domain.MediaKind
import com.vera.feature.catalog.domain.MediaRepository
import com.vera.feature.catalog.domain.PickedMedia
import java.io.ByteArrayInputStream
import java.io.InputStream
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

/** A scripted [AdminCatalogRepository] for ViewModel tests. */
private class FakeAdminCatalogRepository(
    var listResult: CatalogResult<List<AdminFilm>> = CatalogResult.Success(emptyList()),
    var getResult: CatalogResult<AdminFilm> = CatalogResult.Success(SAMPLE_FILM),
    var writeResult: CatalogResult<AdminFilm> = CatalogResult.Success(SAMPLE_FILM),
    var listThrows: Throwable? = null,
    var writeThrows: Throwable? = null,
) : AdminCatalogRepository {
    var listCalls = 0
        private set
    var createCalls = 0
        private set
    var editCalls = 0
        private set
    var publishCalls = 0
        private set
    var unpublishCalls = 0
        private set
    var lastFilter: FilmStatus? = null
        private set
    var lastDraft: FilmDraft? = null
        private set

    override suspend fun listFilms(status: FilmStatus?): CatalogResult<List<AdminFilm>> {
        listCalls++
        lastFilter = status
        listThrows?.let { throw it }
        return listResult
    }

    override suspend fun getFilm(filmId: String): CatalogResult<AdminFilm> = getResult

    override suspend fun createFilm(draft: FilmDraft): CatalogResult<AdminFilm> {
        createCalls++
        lastDraft = draft
        writeThrows?.let { throw it }
        return writeResult
    }

    override suspend fun editFilm(filmId: String, draft: FilmDraft): CatalogResult<AdminFilm> {
        editCalls++
        lastDraft = draft
        writeThrows?.let { throw it }
        return writeResult
    }

    override suspend fun publishFilm(filmId: String): CatalogResult<AdminFilm> {
        publishCalls++
        writeThrows?.let { throw it }
        return writeResult
    }

    override suspend fun unpublishFilm(filmId: String): CatalogResult<AdminFilm> {
        unpublishCalls++
        writeThrows?.let { throw it }
        return writeResult
    }

    companion object {
        val SAMPLE_FILM = AdminFilm(
            id = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
            title = "A Film",
            description = "",
            poster = null,
            releaseYear = 2020,
            durationMs = 5_400_000L,
            status = FilmStatus.Hidden,
            videoSource = null,
            licenseTermsVersionId = null,
        )
    }
}

/** An in-memory [PickedMedia] for tests; it never touches the filesystem. */
private class FakePickedMedia(
    override val displayName: String = "poster.png",
    override val sizeBytes: Long? = 4L,
    override val declaredContentType: String? = "image/png",
) : PickedMedia {
    override fun openStream(): InputStream = ByteArrayInputStream(ByteArray((sizeBytes ?: 0).toInt()))
}

/** A scripted [MediaRepository] for upload tests. */
private class FakeMediaRepository(
    var result: CatalogResult<MediaAsset> = CatalogResult.Success(SAMPLE_ASSET),
    var throws: Throwable? = null,
) : MediaRepository {
    var uploadCalls = 0
        private set
    var lastKind: MediaKind? = null
        private set
    var lastContentId: String? = null
        private set
    var lastReplace: Boolean? = null
        private set
    /** When set, the fake reports progress before returning. */
    var progressReporter: ((Long, Long?) -> Unit)? = null

    override suspend fun upload(
        kind: MediaKind,
        file: PickedMedia,
        contentId: String?,
        replace: Boolean,
        onProgress: (Long, Long?) -> Unit,
    ): CatalogResult<MediaAsset> {
        uploadCalls++
        lastKind = kind
        lastContentId = contentId
        lastReplace = replace
        progressReporter = onProgress
        throws?.let { throw it }
        return result
    }

    companion object {
        val SAMPLE_ASSET = MediaAsset(
            id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
            kind = MediaKind.Poster,
            contentId = null,
            originalFilename = "poster.png",
            contentType = "image/png",
            sizeBytes = 4,
        )
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class AdminCatalogViewModelTest {

    private val dispatcher = StandardTestDispatcher()

    @Before
    fun setUp() {
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    @Test
    fun `loadFilms shows the films`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(
            listResult = CatalogResult.Success(listOf(FakeAdminCatalogRepository.SAMPLE_FILM)),
        )
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms()
        advanceUntilIdle()

        val state = vm.uiState.value as AdminCatalogUiState.FilmList
        assertEquals(1, state.films.size)
        assertFalse(state.isLoading)
    }

    @Test
    fun `loadFilms passes the status filter`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms(FilmStatus.Hidden)
        advanceUntilIdle()

        assertEquals(FilmStatus.Hidden, repo.lastFilter)
        assertEquals(FilmStatus.Hidden, (vm.uiState.value as AdminCatalogUiState.FilmList).filter)
    }

    @Test
    fun `create form submits and returns to the reloaded list`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.startCreate()
        vm.updateForm { it.copy(title = "New Film", durationMinutes = "90") }
        vm.submitForm()
        advanceUntilIdle()

        assertEquals(1, repo.createCalls)
        assertEquals("New Film", repo.lastDraft?.title)
        // 90 minutes become 5_400_000 ms on the wire.
        assertEquals(5_400_000L, repo.lastDraft?.durationMs)
        assertTrue(vm.uiState.value is AdminCatalogUiState.FilmList)
    }

    @Test
    fun `edit form replaces the film fields`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.startEdit(FakeAdminCatalogRepository.SAMPLE_FILM)
        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals("A Film", editor.form.title)
        assertEquals("90", editor.form.durationMinutes)

        vm.updateForm { it.copy(title = "Renamed") }
        vm.submitForm()
        advanceUntilIdle()

        assertEquals(1, repo.editCalls)
        assertEquals("Renamed", repo.lastDraft?.title)
    }

    @Test
    fun `a form error keeps the editor open`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(
            writeResult = CatalogResult.Failure(CatalogError.Validation("invalid_input", "bad")),
        )
        val vm = AdminCatalogViewModel(repo)

        vm.startCreate()
        vm.updateForm { it.copy(title = "X") }
        vm.submitForm()
        advanceUntilIdle()

        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals(CatalogError.Validation("invalid_input", "bad"), editor.form.error)
        assertFalse(editor.form.isSubmitting)
    }

    @Test
    fun `publishing a hidden film calls publish`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.setPublished(FakeAdminCatalogRepository.SAMPLE_FILM, publish = true)
        advanceUntilIdle()

        assertEquals(1, repo.publishCalls)
        assertEquals(0, repo.unpublishCalls)
    }

    @Test
    fun `hiding a published film calls unpublish`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.setPublished(FakeAdminCatalogRepository.SAMPLE_FILM, publish = false)
        advanceUntilIdle()

        assertEquals(1, repo.unpublishCalls)
    }

    @Test
    fun `a failed publish keeps the list and reports an action error, not a load error`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(
            listResult = CatalogResult.Success(listOf(FakeAdminCatalogRepository.SAMPLE_FILM)),
            // The publish endpoint fails (for example a transport failure).
            writeResult = CatalogResult.Failure(CatalogError.Server),
        )
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms()
        advanceUntilIdle()
        vm.setPublished(FakeAdminCatalogRepository.SAMPLE_FILM, publish = true)
        advanceUntilIdle()

        val state = vm.uiState.value as AdminCatalogUiState.FilmList
        // The load error stays null, so the screen keeps showing the list
        // instead of "Could not load films"; the action's failure is separate.
        assertNull(state.error)
        assertEquals(CatalogError.Server, state.actionError)
        assertEquals(1, state.films.size)
        assertFalse(vm.sessionExpired.value)
    }

    @Test
    fun `a successful publish clears any previous action error`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(
            listResult = CatalogResult.Success(listOf(FakeAdminCatalogRepository.SAMPLE_FILM)),
            writeResult = CatalogResult.Failure(CatalogError.Server),
        )
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms()
        advanceUntilIdle()
        vm.setPublished(FakeAdminCatalogRepository.SAMPLE_FILM, publish = true)
        advanceUntilIdle()
        assertEquals(CatalogError.Server, (vm.uiState.value as AdminCatalogUiState.FilmList).actionError)

        // The next publish succeeds and reloads a now-available film.
        val published = FakeAdminCatalogRepository.SAMPLE_FILM.copy(status = FilmStatus.Available)
        repo.writeResult = CatalogResult.Success(published)
        repo.listResult = CatalogResult.Success(listOf(published))
        vm.setPublished(FakeAdminCatalogRepository.SAMPLE_FILM, publish = true)
        advanceUntilIdle()

        val state = vm.uiState.value as AdminCatalogUiState.FilmList
        assertNull(state.actionError)
        assertEquals(FilmStatus.Available, state.films.single().status)
    }

    @Test
    fun `a blank title cannot be submitted`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.startCreate()
        vm.updateForm { it.copy(title = "   ") }
        vm.submitForm()
        advanceUntilIdle()

        assertEquals(0, repo.createCalls)
    }

    @Test
    fun `missing session marks the session expired`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(listResult = CatalogResult.Failure(CatalogError.NoSession))
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms()
        advanceUntilIdle()

        assertTrue(vm.sessionExpired.value)
    }

    @Test
    fun `forbidden is shown as an error, not a session expiry`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository(listResult = CatalogResult.Failure(CatalogError.Forbidden))
        val vm = AdminCatalogViewModel(repo)

        vm.loadFilms()
        advanceUntilIdle()

        assertFalse(vm.sessionExpired.value)
        assertEquals(CatalogError.Forbidden, (vm.uiState.value as AdminCatalogUiState.FilmList).error)
    }

    @Test
    fun `cancelEditor returns to the list`() = runTest(dispatcher) {
        val repo = FakeAdminCatalogRepository()
        val vm = AdminCatalogViewModel(repo)

        vm.startCreate()
        vm.cancelEditor()
        advanceUntilIdle()

        assertTrue(vm.uiState.value is AdminCatalogUiState.FilmList)
        assertNull((vm.uiState.value as AdminCatalogUiState.FilmList).error)
    }

    // --- Media upload -------------------------------------------------------------

    @Test
    fun `picking a poster uploads it and stores the asset id`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())
        advanceUntilIdle()

        assertEquals(1, media.uploadCalls)
        assertEquals(MediaKind.Poster, media.lastKind)
        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, editor.form.poster.assetId)
        assertFalse(editor.form.poster.isUploading)
    }

    @Test
    fun `picking a video uploads it and stores the asset id`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.pickMedia(MediaKind.Video, FakePickedMedia(displayName = "film.mp4", declaredContentType = "video/mp4"))
        advanceUntilIdle()

        assertEquals(1, media.uploadCalls)
        assertEquals(MediaKind.Video, media.lastKind)
        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, editor.form.video.assetId)
        assertFalse(editor.form.video.isUploading)
    }

    @Test
    fun `a picked poster id is written onto the created film`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.updateForm { it.copy(title = "Film") }
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())
        advanceUntilIdle()
        vm.submitForm()
        advanceUntilIdle()

        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, catalog.lastDraft?.poster)
    }

    @Test
    fun `editing a film uploads a replacement bound to its content`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startEdit(FakeAdminCatalogRepository.SAMPLE_FILM)
        vm.pickMedia(MediaKind.Video, FakePickedMedia(displayName = "film.mp4", declaredContentType = "video/mp4"))
        advanceUntilIdle()

        assertEquals(FakeAdminCatalogRepository.SAMPLE_FILM.id, media.lastContentId)
        assertEquals(true, media.lastReplace)
    }

    @Test
    fun `a failed upload is shown and can be retried`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository(result = CatalogResult.Failure(CatalogError.Network))
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())
        advanceUntilIdle()

        var editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals(CatalogError.Network, editor.form.poster.error)
        assertFalse(editor.form.poster.isUploading)

        // Retrying reuses the picked file and succeeds.
        media.result = CatalogResult.Success(FakeMediaRepository.SAMPLE_ASSET)
        vm.retryUpload(MediaKind.Poster)
        advanceUntilIdle()

        editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertNull(editor.form.poster.error)
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, editor.form.poster.assetId)
        assertEquals(2, media.uploadCalls)
    }

    @Test
    fun `clearing a slot removes the asset id`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())
        advanceUntilIdle()
        vm.clearMedia(MediaKind.Poster)
        advanceUntilIdle()

        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertNull(editor.form.poster.assetId)
        assertNull(editor.form.poster.file)
    }

    @Test
    fun `an upload in progress blocks submit`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.updateForm { it.copy(title = "Film") }
        // A picked file sets the uploading state; the upload runs on the test
        // dispatcher, so it has not completed until we advance.
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())

        // Before advancing, the slot reports uploading and the form cannot submit.
        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertTrue(editor.form.poster.isUploading)
        assertFalse(editor.form.canSubmit)
    }

    @Test
    fun `an existing film's media is preserved in the draft`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        val film = FakeAdminCatalogRepository.SAMPLE_FILM.copy(
            poster = "pppppppp-pppp-pppp-pppp-pppppppppppp",
            videoSource = "vvvvvvvv-vvvv-vvvv-vvvv-vvvvvvvvvvvv",
        )
        vm.startEdit(film)
        vm.submitForm()
        advanceUntilIdle()

        assertEquals("pppppppp-pppp-pppp-pppp-pppppppppppp", catalog.lastDraft?.poster)
        assertEquals("vvvvvvvv-vvvv-vvvv-vvvv-vvvvvvvvvvvv", catalog.lastDraft?.videoSource)
    }

    @Test
    fun `a picked poster and video are both written onto the created film`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.updateForm { it.copy(title = "Film") }
        vm.pickMedia(MediaKind.Poster, FakePickedMedia(displayName = "p.png"))
        advanceUntilIdle()
        vm.pickMedia(MediaKind.Video, FakePickedMedia(displayName = "v.mp4", declaredContentType = "video/mp4"))
        advanceUntilIdle()
        vm.submitForm()
        advanceUntilIdle()

        // Both ids must reach the backend; a dropped one means the film is saved
        // without that media even though the admin chose it.
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, catalog.lastDraft?.poster)
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, catalog.lastDraft?.videoSource)
    }

    @Test
    fun `a picked video id is written onto the created film`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        vm.startCreate()
        vm.updateForm { it.copy(title = "Film") }
        vm.pickMedia(MediaKind.Video, FakePickedMedia(displayName = "v.mp4", declaredContentType = "video/mp4"))
        advanceUntilIdle()
        vm.submitForm()
        advanceUntilIdle()

        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, catalog.lastDraft?.videoSource)
    }

    @Test
    fun `reopening a card refetches the stored media`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        // The list the card was opened from is out of date: it carries no media.
        val stale = FakeAdminCatalogRepository.SAMPLE_FILM.copy(poster = null, videoSource = null)
        // The backend, asked directly, has the media stored.
        catalog.getResult = CatalogResult.Success(
            stale.copy(
                poster = "stored-poster-id",
                videoSource = "stored-video-id",
            ),
        )

        vm.startEdit(stale)
        advanceUntilIdle()

        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals("stored-poster-id", editor.form.poster.assetId)
        assertEquals("stored-video-id", editor.form.video.assetId)
    }

    @Test
    fun `a refetch does not clobber media the admin just uploaded`() = runTest(dispatcher) {
        val catalog = FakeAdminCatalogRepository()
        val media = FakeMediaRepository()
        val vm = AdminCatalogViewModel(catalog, media)

        val stale = FakeAdminCatalogRepository.SAMPLE_FILM.copy(poster = null, videoSource = null)
        catalog.getResult = CatalogResult.Success(stale)

        vm.startEdit(stale)
        // The admin uploads a new poster while the refetch is in flight; the
        // refetch must not overwrite the freshly uploaded asset.
        vm.pickMedia(MediaKind.Poster, FakePickedMedia())
        advanceUntilIdle()

        val editor = vm.uiState.value as AdminCatalogUiState.Editor
        assertEquals(FakeMediaRepository.SAMPLE_ASSET.id, editor.form.poster.assetId)
    }
}
