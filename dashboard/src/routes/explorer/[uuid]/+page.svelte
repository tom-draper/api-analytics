<script lang="ts">
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import formatUUID from '#lib/uuid.js';
	import { ColumnIndex } from '#lib/consts.js';
	import { getServerURL } from '#lib/url.js';
	import { fetchNextPage, hasMorePages } from '#lib/fetchRequests.js';
	import { dataStore } from '#lib/dataStore.js';
	import Navigation from '#components/explorer/navigation/Navigation.svelte';
	import Viewer from '#components/explorer/Viewer.svelte';
	import { statusBad, statusError, statusRedirect, statusSuccess } from '#lib/status.js';
	import { defaultFilter, extendFilter, type Filter } from '#lib/filter.js';
	import { searchRequests } from '#lib/search.js';
	import { nextDay, toDay } from '#lib/date.js';

	const userID = formatUUID(page.params.uuid ?? '');

	// Set from the first page's server-reported page_size so pagination never
	// depends on a value hardcoded in the dashboard.
	let firstPageHasMore = false;

	async function fetchData() {
		const url = getServerURL();

		let data: DashboardData = { requests: [], userAgents: {} };
		try {
			const response = await fetch(`${url}/api/requests/${userID}/1`, {
				signal: AbortSignal.timeout(250000),
				keepalive: true
			});

			const body = await response.json();
			if (response.ok && response.status === 200) {
				data = { requests: body.requests, userAgents: body.user_agents };
				firstPageHasMore = hasMorePages(body);
				dataStore.set(data);
			}
		} catch (e) {
			console.log(e);
		}

		return data;
	}

	async function fetchAdditionalPages() {
		let page = 2;
		let outcome: 'more' | 'done' | 'failed';
		do {
			outcome = await fetchAdditionalPage(page);
			page++;
		} while (outcome === 'more');

		if (outcome === 'failed') {
			// Partial data: keep showing it, but don't cache it as complete.
			dataStore.set(null);
			console.error(`Failed to load request page ${page - 1}; showing partial data.`);
		}
	}

	async function fetchAdditionalPage(page: number): Promise<'more' | 'done' | 'failed'> {
		const result = await fetchNextPage(userID, page);
		if (result.kind === 'failed') return 'failed';
		if (result.kind === 'empty') return 'done';
		const body = result.body;

		dataStore.set({
			requests: data.requests.concat(body.requests),
			userAgents: { ...data.userAgents, ...body.user_agents }
		});
		return hasMorePages(body) ? 'more' : 'done';
	}

	function isDemo() {
		return page.params.uuid === 'demo';
	}

	async function getDashboardData() {
		if (isDemo()) {
			return await getDemoData();
		}

		return await fetchData();
	}

	// async function getDemoData() {
	// 	return new Promise<DashboardData>((resolve) => {
	// 		const data = generateDemoData();
	// 		setTimeout(() => {
	// 			resolve(data);
	// 		});
	// 	});
	// }
	async function getDemoData() {
		return new Promise<DashboardData>((resolve) => {
			const worker = new Worker(new URL('../../../lib/worker.ts', import.meta.url), {
				type: 'module'
			});

			worker.onmessage = (event) => {
				resolve(event.data);
				worker.terminate(); // Cleanup worker after use
			};

			worker.postMessage(null);
		});
	}

	/**
	 * Shows a new set of requests. Rows are copied because the dashboard page
	 * shares them through the store, with their dates still as strings.
	 */
	function setData(value: DashboardData) {
		const requests = value.requests.map((row) => {
			const copy: RequestsData[number] = [...row];
			copy[ColumnIndex.CreatedAt] = new Date(row[ColumnIndex.CreatedAt]);
			return copy;
		});
		sortByTime(requests);

		filter = extendFilter(filter, data.requests, requests);
		data = { requests, userAgents: value.userAgents };
	}

	function sortByTime(data: RequestsData) {
		data.sort((a, b) => {
			return a[ColumnIndex.CreatedAt].getTime() - b[ColumnIndex.CreatedAt].getTime();
		});
	}

	function applyFilter(data: RequestsData, filter: Filter) {
		const filteredData: RequestsData = [];
		const startDate = toDay(new Date(filter.timespan[0]));
		const endDate = toDay(nextDay(new Date(filter.timespan[1])));
		for (const row of data) {
			const status = row[ColumnIndex.Status];
			if (
				((filter.status.success && statusSuccess(status)) ||
					(filter.status.redirect && statusRedirect(status)) ||
					(filter.status.client && statusBad(status)) ||
					(filter.status.server && statusError(status))) &&
				row[ColumnIndex.CreatedAt] >= startDate &&
				row[ColumnIndex.CreatedAt] <= endDate &&
				row[ColumnIndex.ResponseTime] >= filter.responseTime[0] &&
				row[ColumnIndex.ResponseTime] <= filter.responseTime[1] &&
				filter.methods[row[ColumnIndex.Method]] &&
				filter.hostnames[row[ColumnIndex.Hostname]]
			) {
				filteredData.push(row);
			}
		}

		return filteredData;
	}

	let data = $state.raw<DashboardData>({ requests: [], userAgents: {} });
	let filteredRequests = $state.raw<RequestsData>([]);
	let filter = $state<Filter>(defaultFilter([]));
	let query = $state('');
	const matchingRequests = $derived(searchRequests(filteredRequests, data.userAgents, query));

	$effect(() => {
		if (data && filter) {
			// A plain copy, as reading reactive state for every row is slow
			filteredRequests = applyFilter(data.requests, $state.snapshot(filter));
		}
	});

	async function load() {
		const fetched = await getDashboardData();
		if (isDemo()) {
			setData(fetched);
		} else if (firstPageHasMore) {
			// Fetch page 2 and onwards if initial fetch didn't get all data
			await fetchAdditionalPages();
		}
	}

	onMount(() => {
		// Fetched pages arrive here too, as each one is written to the store
		const unsubscribe = dataStore.subscribe((value) => {
			if (value) {
				setData(value);
			}
		});

		if (data.requests.length === 0) {
			load();
		}

		return unsubscribe;
	});
</script>

<main>
	<div class="flex">
		<Navigation bind:data bind:filteredRequests bind:filter />
		<Viewer {data} filteredData={matchingRequests} bind:query />
	</div>
</main>
