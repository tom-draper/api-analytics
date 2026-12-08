<script lang="ts">
	import { periodToMarkers, type MonitorPeriod } from '#lib/period.js';
	import type { PlotlyDiv } from '#lib/plotly.js';

	function getPlotLayout() {
		return {
			title: false,
			autosize: true,
			margin: { r: 30, l: 55, t: 10, b: 20, pad: 10 },
			hovermode: 'closest',
			plot_bgcolor: 'transparent',
			paper_bgcolor: 'transparent',
			height: 120,
			yaxis: {
				title: null,
				gridcolor: 'gray',
				showgrid: false,
				fixedrange: true
			},
			xaxis: {
				title: { text: 'Date' },
				showgrid: false,
				fixedrange: true,
				visible: false
			},
			dragmode: false
		};
	}

	function bars(data: Sample[], period: MonitorPeriod) {
		const markers = periodToMarkers(period);

		if (!markers) {
			return;
		}

		const dates: (Date | null)[] = Array.from({ length: markers });
		const x: (number | null)[] = Array.from({ length: markers });
		const requests: (number | null)[] = Array.from({ length: markers });
		for (let i = 0; i < markers; i++) {
			if (i < data.length) {
				requests[markers - i - 1] = data[i].responseTime;
				dates[markers - i - 1] = data[i].createdAt;
			}
			x[markers - i - 1] = i;
		}

		for (let i = 0; i < dates.length; i++) {
			if (dates[i] !== null) {
				continue;
			}

			if (i === 0) {
				dates[i] = new Date();
			} else {
				// 30 mins from previous date
				const prev = new Date(dates[i - 1]!);
				prev.setMinutes(prev.getMinutes() - 30);
				dates[i] = prev;
			}
		}

		return [
			{
				x: x,
				y: requests,
				type: 'bar',
				marker: { color: 'var(--dim-text)' },
				fill: 'tonexty',
				text: dates,
				hovertemplate: `<b>%{y:.0f}ms</b><br>%{text|%d %b %Y %H:%M:%S}</b><extra></extra>`,
				showlegend: false
			}
		];
	}

	function getPlotData(data: Sample[], period: MonitorPeriod) {
		return {
			data: bars(data, period),
			layout: getPlotLayout(),
			config: {
				responsive: true,
				showSendToCloud: false,
				displayModeBar: false
			}
		};
	}

	function generatePlot(div: PlotlyDiv, data: Sample[], period: MonitorPeriod) {
		if (div.data) {
			refreshPlot(div, data, period);
		} else {
			newPlot(div, data, period);
		}
	}

	function newPlot(div: PlotlyDiv, data: Sample[], period: MonitorPeriod) {
		const plotData = getPlotData(data, period);
		Plotly.newPlot(div, plotData.data, plotData.layout, plotData.config);
	}

	function refreshPlot(div: PlotlyDiv, data: Sample[], period: MonitorPeriod) {
		Plotly.react(div, bars(data, period), getPlotLayout());
	}

	let { data, period }: { data: Sample[]; period: MonitorPeriod } = $props();

	let plotDiv = $state<PlotlyDiv | undefined>(undefined);

	$effect(() => {
		if (plotDiv && data) generatePlot(plotDiv, data, period);
	});
</script>

<div class="plot-wrapper">
	<div class="plot-div" bind:this={plotDiv}>
		<!-- Plotly chart will be drawn inside this DIV -->
	</div>
</div>
