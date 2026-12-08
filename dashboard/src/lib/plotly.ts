import { periodToDays, type Period } from '#lib/period.js';

const config = { responsive: true, showSendToCloud: false, displayModeBar: false };

/** An HTMLDivElement bound to a Plotly chart, exposing the properties Plotly attaches. */
export type PlotlyDiv = HTMLDivElement & {
	data?: unknown;
	on?: (event: string, handler: (data: any) => void) => void;
	removeAllListeners?: (event: string) => void;
};

/** Calls react() if the chart exists, newPlot() otherwise. Shared by all chart components. */
export function renderPlot(plotDiv: PlotlyDiv, data: object[], layout: object): void {
	if (plotDiv.data) {
		Plotly.react(plotDiv, data, layout);
	} else {
		Plotly.newPlot(plotDiv, data, layout, config);
	}
}

/**
 * Wires plotly_click and plotly_legendclick handlers on a chart so clicking a
 * slice or its legend entry invokes onSelect with the slice label. Removes any
 * previously attached listeners first so it is safe to call on every re-render.
 */
export function attachSelectHandlers(plotDiv: PlotlyDiv, onSelect: (label: string) => void): void {
	plotDiv.removeAllListeners?.('plotly_click');
	plotDiv.removeAllListeners?.('plotly_legendclick');

	plotDiv.on?.('plotly_click', (data: any) => {
		const label = data.points[0]?.label;
		if (label) onSelect(label);
	});
	plotDiv.on?.('plotly_legendclick', (data: any) => {
		const label = data.node?.querySelector?.('.legendtext')?.textContent?.trim();
		if (label) onSelect(label);
		return false;
	});
}

/**
 * Renders a donut/pie trace with the shared donut layout, nudges a resize so
 * Plotly sizes the chart correctly inside flex layouts, and wires slice/legend
 * click selection. Shared by the Version and device donut charts.
 */
export function renderDonut(
	plotDiv: PlotlyDiv,
	data: object[],
	width: number | undefined,
	onSelect: (label: string) => void
): void {
	renderPlot(plotDiv, data, donutLayout(width));
	window?.dispatchEvent(new Event('resize'));
	attachSelectHandlers(plotDiv, onSelect);
}

/** Layout for Requests / Users / SuccessRate sparklines */
export function sparklineLayout() {
	return {
		title: false,
		autosize: true,
		margin: { r: 0, l: 0, t: 0, b: 0, pad: 0 },
		hovermode: false,
		plot_bgcolor: 'transparent',
		paper_bgcolor: 'transparent',
		height: 60,
		yaxis: { gridcolor: 'gray', showgrid: false, fixedrange: true, dragmode: false },
		xaxis: { visible: false, dragmode: false },
		dragmode: false
	};
}

/** Data trace for Requests / Users / SuccessRate sparklines */
export function sparklineData(buckets: number[]) {
	return [
		{
			x: [...Array(buckets.length).keys()],
			y: buckets,
			type: 'lines',
			marker: { color: 'transparent' },
			showlegend: false,
			line: { shape: 'spline', smoothing: 1, color: '#3FCF8E30' },
			fill: 'tozeroy',
			fillcolor: '#3fcf8e15'
		}
	];
}

/** Layout for Client / DeviceType / OperatingSystem / Version donut charts */
export function donutLayout(width?: number) {
	return {
		title: false,
		autosize: true,
		margin: { r: 30, l: 30, t: 25, b: 25, pad: 0 },
		hovermode: 'closest',
		plot_bgcolor: 'transparent',
		paper_bgcolor: 'transparent',
		height: 196,
		...(width !== undefined ? { width } : {}),
		legend: { itemclick: false, itemdoubleclick: false },
		yaxis: {
			title: { text: 'Requests' },
			gridcolor: 'gray',
			showgrid: false,
			fixedrange: true
		},
		xaxis: { visible: false },
		dragmode: false
	};
}

/** Build donut chart data by aggregating UA IDs through a getter function */
export function buildDonutData(
	uaIdCount: { [id: number]: number },
	userAgents: UserAgents,
	getter: (ua: string) => string,
	colors: string[],
	selectedLabel?: string | null,
	colorMap?: Map<string, string>
): object[] {
	const count: { [key: string]: number } = {};
	for (const [uaId, c] of Object.entries(uaIdCount)) {
		const ua = userAgents[uaId as unknown as number] || '';
		const key = getter(ua);
		count[key] = (count[key] ?? 0) + c;
	}
	const dataPoints = Object.entries(count).sort((a, b) => b[1] - a[1]);
	const labels = dataPoints.map(([k]) => k);
	const values = dataPoints.map(([, v]) => v);
	let markerColors: string[];
	if (colorMap) {
		for (const label of labels) {
			if (!colorMap.has(label)) colorMap.set(label, colors[colorMap.size % colors.length]);
		}
		markerColors = labels.map((l) => colorMap.get(l)!);
	} else {
		markerColors = colors;
	}
	const pull =
		selectedLabel != null ? labels.map((l) => (l === selectedLabel ? 0.08 : 0)) : undefined;
	return [
		{
			values,
			labels,
			type: 'pie',
			hole: 0.6,
			marker: { colors: markerColors },
			...(pull ? { pull } : {})
		}
	];
}

/** Format a bucket start date as a time range label based on period bucket size */
export function bucketRange(date: Date, period: Period): string {
	const pad = (n: number) => String(n).padStart(2, '0');
	if (period === '24 hours') {
		const end = new Date(date.getTime() + 5 * 60 * 1000);
		return `${pad(date.getHours())}:${pad(date.getMinutes())}-${pad(end.getHours())}:${pad(end.getMinutes())}`;
	} else if (period === 'week') {
		const end = new Date(date.getTime() + 60 * 60 * 1000);
		const day = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][date.getDay()];
		return `${day} ${pad(date.getHours())}:00-${pad(end.getHours())}:00`;
	} else if (period === 'month') {
		const end = new Date(date.getTime() + 6 * 60 * 60 * 1000);
		return `${date.toLocaleDateString([], { day: 'numeric', month: 'short' })} ${pad(date.getHours())}:00-${pad(end.getHours())}:00`;
	} else {
		return date.toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' });
	}
}

/** Layout for ActivityRequests / ActivityResponseTime bar charts */
export function activityLayout(period: Period, yAxisTitle: string, barmode?: string) {
	const days = periodToDays(period);
	const periodAgo = days !== null ? new Date(Date.now() - days * 86_400_000) : null;
	return {
		title: false,
		autosize: true,
		margin: { r: 35, l: 70, t: 20, b: 20, pad: 10 },
		hovermode: 'closest',
		plot_bgcolor: 'transparent',
		paper_bgcolor: 'transparent',
		height: 159,
		...(barmode ? { barmode } : {}),
		yaxis: {
			title: { text: yAxisTitle },
			gridcolor: 'gray',
			showgrid: false,
			fixedrange: true
		},
		xaxis: {
			title: { text: 'Date' },
			showgrid: false,
			fixedrange: true,
			...(periodAgo !== null ? { range: [periodAgo, new Date()] } : {}),
			visible: false
		},
		dragmode: false
	};
}
