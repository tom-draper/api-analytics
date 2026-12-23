import { ColumnIndex } from './consts';

function escapeCSV(value: unknown): string {
	if (value === null || value === undefined) return '';
	if (typeof value === 'number') return String(value);

	let str = value instanceof Date ? value.toISOString() : String(value);
	// Paths, user agents and referrers are chosen by whoever sent the request.
	// A leading quote stops spreadsheets from running them as formulas.
	if (/^[=+\-@\t\r]/.test(str)) str = `'${str}`;
	return /[",\r\n]/.test(str) ? `"${str.replace(/"/g, '""')}"` : str;
}

function convertLineToCSV(line: RequestsData[number], userAgents: UserAgents) {
	return Array.from(line as ArrayLike<unknown>, (value, i) =>
		escapeCSV(i === ColumnIndex.UserAgent ? userAgents[value as number] : value)
	).join(',');
}

function convertToCSV(data: RequestsData, columns: string[], userAgents: UserAgents) {
	let str = columns.join(',') + '\r\n';
	for (let i = 0; i < data.length; i++) {
		const line = convertLineToCSV(data[i], userAgents);
		str += line + '\r\n';
	}
	return str;
}

export default function exportCSV(data: RequestsData, columns: string[], userAgents: UserAgents) {
	const csv = convertToCSV(data, columns, userAgents);
	const exportedFilename = `api_analytics_${new Date().toJSON().replace(/[- .]/g, '_')}.csv`;
	const blob = new Blob([csv], { type: 'text/csv;charset=utf-8;' });

	const link = document.createElement('a');
	if (link.download !== undefined) {
		// Browsers that support HTML5 download attribute
		const url = URL.createObjectURL(blob);
		link.setAttribute('href', url);
		link.setAttribute('download', exportedFilename);
		link.style.visibility = 'hidden';
		document.body.appendChild(link);
		link.click();
		document.body.removeChild(link);
		// Revoking straight away can cancel the download in some browsers
		setTimeout(() => URL.revokeObjectURL(url), 60000);
	}
}
