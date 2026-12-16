package com.vera.feature.catalog.presentation

import com.vera.feature.catalog.domain.CatalogError
import com.vera.feature.catalog.domain.CatalogItem
import com.vera.feature.catalog.domain.CatalogRepository
import com.vera.feature.catalog.domain.CatalogResult
import com.vera.feature.catalog.domain.ContentType
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/** A scripted [CatalogRepository] for ViewModel tests. */
private class FakeCatalogRepository(
    var listResult: CatalogResult<List<CatalogItem>> = CatalogResult.Success(emptyList()),
    var getResult: CatalogResult<CatalogItem> = CatalogResult.Success(SAMPLE_ITEM),
    var listThrows: Throwable? = null,
) : CatalogRepository {
    var listCalls = 0
        private set

    /** When set, the first list call suspends here until completed or cancelled. */
    var firstCallGate: CompletableDeferred<Unit>? = null

    override suspend fun listContent(type: ContentType?): CatalogResult<List<CatalogItem>> {
        listCalls++
        if (listCalls == 1) firstCallGate?.await()
        listThrows?.let { throw it }
        return listResult
    }

    override suspend fun getContent(contentId: String): CatalogResult<CatalogItem> = getResult

    companion object {
        val SAMPLE_ITEM = CatalogItem(
            id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
            type = ContentType.Movie,
            title = "A Film",
            description = "",
            poster = null,
            releaseYear = 2020,
            durationMs = 5_400_000L,
        )
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class CatalogViewModelTest {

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
    fun `load shows the catalog items`() = runTest(dispatcher) {
        val repo = FakeCatalogRepository(listResult = CatalogResult.Success(listOf(FakeCatalogRepository.SAMPLE_ITEM)))
        val vm = CatalogViewModel(repo)

        vm.load()
        advanceUntilIdle()

        val state = vm.uiState.value
        assertEquals(1, state.items.size)
        assertFalse(state.isLoading)
        assertNull(state.error)
    }

    @Test
    fun `empty catalog is exposed as empty`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository(listResult = CatalogResult.Success(emptyList())))

        vm.load()
        advanceUntilIdle()

        assertTrue(vm.uiState.value.isEmpty)
    }

    @Test
    fun `load error is exposed`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository(listResult = CatalogResult.Failure(CatalogError.Network)))

        vm.load()
        advanceUntilIdle()

        assertEquals(CatalogError.Network, vm.uiState.value.error)
    }

    @Test
    fun `select while picking emits the chosen item`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository())

        vm.load(isPicking = true)
        advanceUntilIdle()
        vm.select(FakeCatalogRepository.SAMPLE_ITEM)

        assertEquals(FakeCatalogRepository.SAMPLE_ITEM, vm.picked.value)
    }

    @Test
    fun `select while not picking is ignored`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository())

        vm.load(isPicking = false)
        advanceUntilIdle()
        vm.select(FakeCatalogRepository.SAMPLE_ITEM)

        assertNull(vm.picked.value)
    }

    @Test
    fun `consumePick clears the one-shot signal`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository())
        vm.load(isPicking = true)
        advanceUntilIdle()
        vm.select(FakeCatalogRepository.SAMPLE_ITEM)

        vm.consumePick()

        assertNull(vm.picked.value)
    }

    @Test
    fun `repeated load while in flight keeps only the latest result`() = runTest(dispatcher) {
        // First load is slow and would return a stale (pre-publish) catalog.
        val repo = FakeCatalogRepository(listResult = CatalogResult.Success(listOf(FakeCatalogRepository.SAMPLE_ITEM)))
        val gate = CompletableDeferred<Unit>()
        repo.firstCallGate = gate
        val vm = CatalogViewModel(repo)

        vm.load()
        runCurrent()
        // A second load (e.g. the picker reopened after a publish) must start a
        // fresh request instead of being silently dropped.
        val fresh = FakeCatalogRepository.SAMPLE_ITEM.copy(id = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")
        repo.listResult = CatalogResult.Success(listOf(fresh))
        vm.load()
        advanceUntilIdle()

        // The latest requested catalog is shown; the stale response never wins.
        assertEquals(2, repo.listCalls)
        assertEquals(fresh, vm.uiState.value.items.single())
        assertFalse(vm.uiState.value.isLoading)
    }

    @Test
    fun `a reload after publication exposes the newly published film`() = runTest(dispatcher) {
        val repo = FakeCatalogRepository(listResult = CatalogResult.Success(emptyList()))
        val vm = CatalogViewModel(repo)

        // Before publish: catalog is empty.
        vm.load()
        advanceUntilIdle()
        assertTrue(vm.uiState.value.isEmpty)

        // After publish, the next load (the picker opening) sees the film.
        val published = FakeCatalogRepository.SAMPLE_ITEM
        repo.listResult = CatalogResult.Success(listOf(published))
        vm.load(isPicking = true)
        advanceUntilIdle()

        assertEquals(published, vm.uiState.value.items.single())
    }

    @Test
    fun `unexpected throw becomes a server error`() = runTest(dispatcher) {
        val vm = CatalogViewModel(FakeCatalogRepository(listThrows = IllegalStateException("boom")))

        vm.load()
        advanceUntilIdle()

        assertEquals(CatalogError.Server, vm.uiState.value.error)
    }
}
