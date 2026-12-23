export function formatPath(path: string, query: string): string {
	const basePath = import.meta.env.VITE_RELATIVE_DASHBOARD_URL || '';
	return `${basePath}${path}${query ? `?${query}` : ''}`;
}

/** The part of a path or URL before its query string. */
export function stripParams(value: string): string {
	return value.split('?')[0];
}
