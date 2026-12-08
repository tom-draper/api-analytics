/// <reference lib="webworker" />
import generateDemoData from '#lib/demo.js';

self.onmessage = async () => {
	const data = generateDemoData();
	postMessage(data);
};
