import { ColumnIndex, methodMap } from '#lib/consts.js';

type Row = RequestsData[number];
type Matcher = (row: Row) => boolean;

const fields = new Map<string, ColumnIndex>(
	Object.entries({
		path: ColumnIndex.Path,
		hostname: ColumnIndex.Hostname,
		ip_address: ColumnIndex.IPAddress,
		user_id: ColumnIndex.UserID,
		user_agent: ColumnIndex.UserAgent,
		method: ColumnIndex.Method,
		status: ColumnIndex.Status,
		response_time: ColumnIndex.ResponseTime,
		location: ColumnIndex.Location,
		referrer: ColumnIndex.Referrer
	})
);

// Columns searched by a term that doesn't name a field
const textColumns = [
	ColumnIndex.Path,
	ColumnIndex.Hostname,
	ColumnIndex.IPAddress,
	ColumnIndex.UserID
];

/**
 * Returns the requests matching a search query, made up of terms separated by
 * spaces. Matching ignores case, * stands for any text, and quotes allow spaces.
 *
 * - `text` is found anywhere in the path, hostname, IP address or user ID
 * - `field:value` matches the whole field
 * - `field:>value` (or >=, <, <=) compares a status or response time
 *
 * A request must match every term, except that values given for the same field
 * are alternatives: `status:404 status:500` finds both.
 */
export function searchRequests(
	requests: RequestsData,
	userAgents: UserAgents,
	query: string
): RequestsData {
	const matchers = parseQuery(query, userAgents);
	if (matchers.length === 0) return requests;
	return requests.filter((row) => matchers.every((matches) => matches(row)));
}

function parseQuery(query: string, userAgents: UserAgents): Matcher[] {
	const matchers: Matcher[] = [];
	const fieldPatterns = new Map<ColumnIndex, string[]>();

	for (const term of query.match(/(?:[^\s"]|"[^"]*"?)+/g) ?? []) {
		const [, name, rawValue] = term.match(/^(\w+):(.*)$/s) ?? [];
		const column = name ? fields.get(name.toLowerCase()) : undefined;
		const value = (column === undefined ? term : rawValue).replaceAll('"', '');
		// Nothing to match yet, such as a field name still being typed
		if (!value) continue;

		if (column === undefined) {
			matchers.push(textMatcher(value));
			continue;
		}

		const isNumeric = column === ColumnIndex.Status || column === ColumnIndex.ResponseTime;
		const [, operator, limit] = (isNumeric && value.match(/^([<>]=?)(.*)$/)) || [];
		if (operator) {
			if (limit && !Number.isNaN(Number(limit))) {
				matchers.push(comparisonMatcher(column, operator, Number(limit)));
			}
			continue;
		}

		fieldPatterns.set(column, [...(fieldPatterns.get(column) ?? []), toPattern(value)]);
	}

	for (const [column, patterns] of fieldPatterns) {
		matchers.push(fieldMatcher(column, patterns, userAgents));
	}
	return matchers;
}

/** Converts a value to a regular expression source in which only * is special. */
function toPattern(value: string) {
	return value
		.split(/\*+/)
		.map((part) => part.replace(/[.+?^${}()|[\]\\]/g, '\\$&'))
		.join('.*');
}

function textMatcher(value: string): Matcher {
	const regex = new RegExp(toPattern(value), 'is');
	return (row) =>
		textColumns.some((column) => {
			const text = row[column];
			return text !== null && regex.test(String(text));
		});
}

function comparisonMatcher(column: ColumnIndex, operator: string, limit: number): Matcher {
	switch (operator) {
		case '>':
			return (row) => Number(row[column]) > limit;
		case '>=':
			return (row) => Number(row[column]) >= limit;
		case '<':
			return (row) => Number(row[column]) < limit;
		default:
			return (row) => Number(row[column]) <= limit;
	}
}

function fieldMatcher(column: ColumnIndex, patterns: string[], userAgents: UserAgents): Matcher {
	const regex = new RegExp(`^(?:${patterns.join('|')})$`, 'is');
	// Values repeat across many requests, so each is only tested once
	const results = new Map<unknown, boolean>();
	return (row) => {
		const value = row[column];
		let result = results.get(value);
		if (result === undefined) {
			const text = displayText(row, column, userAgents);
			result = text !== null && text !== undefined && regex.test(String(text));
			results.set(value, result);
		}
		return result;
	};
}

/** The value as shown to the user, for columns that store a code or an ID. */
function displayText(row: Row, column: ColumnIndex, userAgents: UserAgents) {
	switch (column) {
		case ColumnIndex.Method:
			return methodMap[row[ColumnIndex.Method]];
		case ColumnIndex.UserAgent:
			return userAgents[row[ColumnIndex.UserAgent] as number];
		default:
			return row[column];
	}
}
