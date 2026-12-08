import { replaceState } from '$app/navigation';
import { page } from '$app/state';

/** Sets (or deletes, for null) each param, then replaces the history entry once. */
export function setParams(params: Record<string, string | null>) {
	const url = new URL(page.url.href);
	for (const [key, value] of Object.entries(params)) {
		if (value === null) {
			url.searchParams.delete(key);
		} else {
			url.searchParams.set(key, value);
		}
	}
	replaceState(url, page.state);
}

export function setParam(param: string, value: string | null) {
	setParams({ [param]: value });
}

/**
 * Toggles a selection target and keeps the matching URL param in sync: clicking
 * the already-selected value clears it, otherwise it becomes the new selection.
 * `set` writes the bindable target ($state can't be assigned through a plain ref).
 */
export function toggleParam<T extends string | number>(
	key: string,
	value: T,
	current: T | null,
	set: (next: T | null) => void
) {
	if (current === value) {
		set(null);
		setParam(key, null);
	} else {
		set(value);
		setParam(key, String(value));
	}
}
