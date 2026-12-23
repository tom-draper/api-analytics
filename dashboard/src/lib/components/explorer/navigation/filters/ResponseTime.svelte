<script lang="ts">
	import { ColumnIndex } from '#lib/consts.js';
	import { type Filter } from '#lib/filter.js';
	import RangeSlider from 'svelte-range-slider-pips';

	let { filter = $bindable(), data = $bindable() }: { filter: Filter; data: DashboardData } =
		$props();

	let values = $state<[number, number]>([0, 0]);
	const range = $derived(responseTimeRange(data));

	function responseTimeRange(data: DashboardData) {
		let min = Infinity;
		let max = 0;
		for (const row of data.requests) {
			const responseTime = row[ColumnIndex.ResponseTime];
			if (responseTime < min) {
				min = responseTime;
			}
			if (responseTime > max) {
				max = responseTime;
			}
		}

		return { min, max };
	}

	$effect(() => {
		const [from, to] = filter.responseTime;
		values = [Math.max(range.min, from), Math.min(range.max, to)];
	});

	/**
	 * Applies the selected range. A handle left at the edge of the data sets no
	 * limit, so slower or faster requests loaded later are still shown.
	 */
	function setResponseTime(selected: number[]) {
		const from = Math.min(...selected);
		const to = Math.max(...selected);
		filter.responseTime = [from <= range.min ? 0 : from, to >= range.max ? Infinity : to];
	}
</script>

{#if range.max > range.min}
	<div class="px-2 pb-3 pt-2">
		<RangeSlider
			min={range.min}
			max={range.max}
			bind:values
			pips={false}
			first={true}
			pushy={true}
			on:stop={(e) => {
				setResponseTime(e.detail.values);
			}}
		/>
		<div class="flex flex-col justify-between">
			<div class="grid place-items-center pb-1 text-center text-[14px]">
				<div class="flex w-full px-1">
					<div class="flex-grow text-left">
						{range.min} ms
					</div>
					<div class="flex-grow text-right">
						{range.max} ms
					</div>
				</div>
			</div>
		</div>
	</div>
{/if}
