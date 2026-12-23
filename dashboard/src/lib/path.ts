export function formatPath(path: string, query: string): string {
	const basePath = import.meta.env.VITE_RELATIVE_DASHBOARD_URL || '';
	return `${basePath}${path}${query ? `?${query}` : ''}`;
}

/** The part of a path or URL before its query string. */
export function stripParams(value: string): string {
	return value.split('?')[0];
}

/** The API version segment of a path, e.g. 'v2' for '/api/v2/users', or null. */
export function pathVersion(path: string): string | null {
	return path.match(/[^a-z0-9](v\d+)(?![a-z0-9])/i)?.[1] ?? null;
}
