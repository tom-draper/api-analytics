<?php

declare(strict_types=1);

namespace ApiAnalytics\Core;

/**
 * Core analytics client that handles request buffering and batched posting.
 *
 * Requests are buffered in memory until the script terminates, then added to a
 * file shared with the other PHP processes. Whichever process finds that the last
 * upload was over 60 seconds ago sends everything to the API Analytics server.
 */
class Client
{
    private const FLUSH_INTERVAL_SECONDS = 60;

    // The server ignores anything beyond this many requests in one upload.
    private const MAX_BATCH_SIZE = 2000;

    // Limits how much is kept while the server is unreachable.
    private const MAX_BUFFERED = 10000;

    // Analytics posting is best-effort, so keep timeouts short: the flush runs
    // synchronously at request shutdown, and a slow or unreachable server must
    // not tie up the PHP-FPM worker for long.
    private const POST_TIMEOUT_SECONDS = 5;
    private const CONNECT_TIMEOUT_SECONDS = 2;

    private string $apiKey;
    private string $framework;
    private Config $config;

    /** @var RequestData[] */
    private array $requests = [];
    private float $lastPosted;
    private bool $shutdownRegistered = false;

    public function __construct(string $apiKey, string $framework, ?Config $config = null)
    {
        $this->apiKey = $apiKey;
        $this->framework = $framework;
        $this->config = $config ?? new Config();
        $this->lastPosted = microtime(true);

        $this->registerShutdown();
    }

    /**
     * Log a request to the buffer.
     */
    public function logRequest(RequestData $requestData): void
    {
        if (empty($this->apiKey)) {
            return;
        }

        if (count($this->requests) < self::MAX_BUFFERED) {
            $this->requests[] = $requestData;
        }

        $now = microtime(true);
        if (($now - $this->lastPosted) > self::FLUSH_INTERVAL_SECONDS) {
            $this->postRequests(self::FLUSH_INTERVAL_SECONDS);
        }
    }

    /**
     * Create RequestData from a request context.
     */
    public function createRequestData(array $context, int $responseTime, int $status): RequestData
    {
        return new RequestData(
            $this->config->extractHostname($context),
            $this->config->extractIpAddress($context),
            $this->config->extractUserAgent($context),
            $this->config->extractPath($context),
            Mappers::getMethod($context),
            $responseTime,
            $status,
            $this->config->extractUserId($context)
        );
    }

    /**
     * Upload all buffered requests now, without waiting for the next interval.
     * This is not needed for each web request, and the server rejects uploads
     * that are too frequent.
     */
    public function flush(): void
    {
        $this->postRequests(0);
    }

    /**
     * Get the current buffer size.
     */
    public function getBufferSize(): int
    {
        return count($this->requests);
    }

    /**
     * Get the configuration instance.
     */
    public function getConfig(): Config
    {
        return $this->config;
    }

    /**
     * Get the framework name.
     */
    public function getFramework(): string
    {
        return $this->framework;
    }

    private function registerShutdown(): void
    {
        if (!$this->shutdownRegistered) {
            register_shutdown_function([$this, 'shutdownFlush']);
            $this->shutdownRegistered = true;
        }
    }

    /**
     * Flush handler run at script shutdown. On PHP-FPM it finalises the HTTP
     * response first, so the buffered analytics POST runs after the client has
     * already received the response and cannot add to its latency.
     */
    public function shutdownFlush(): void
    {
        if (function_exists('fastcgi_finish_request')) {
            fastcgi_finish_request();
        }

        $this->postRequests(self::FLUSH_INTERVAL_SECONDS);
    }

    /**
     * Hand the buffer to the spool, then upload everything in it if the last
     * attempt by any process was at least $intervalSeconds ago.
     */
    private function postRequests(int $intervalSeconds): void
    {
        if (empty($this->apiKey) || count($this->requests) === 0) {
            return;
        }

        $requests = $this->requests;
        $this->requests = [];
        $this->lastPosted = microtime(true);

        // A client can put invalid bytes in its path or user agent. Substitute
        // them, because json_encode would otherwise reject the request.
        $lines = array_map(
            fn(RequestData $r) => (string) json_encode($r->toArray(), JSON_INVALID_UTF8_SUBSTITUTE),
            $requests
        );

        $spool = $this->createSpool();
        $pending = $spool->exchange($lines, $intervalSeconds);

        if ($pending !== null) {
            $unsent = $this->upload($pending);
            if ($unsent !== []) {
                $spool->restore($unsent);
            }
            return;
        }

        // There is no usable temporary directory, so requests can only be kept
        // in memory for as long as this process lives.
        $unsent = $this->upload($lines);
        if ($unsent !== []) {
            $this->requests = array_slice($requests, -count($unsent));
        }
    }

    /**
     * Requests can only share an upload if everything else in it is the same.
     */
    private function createSpool(): Spool
    {
        $name = hash('sha256', implode("\n", [
            $this->config->getApiEndpoint(),
            $this->apiKey,
            $this->framework,
            $this->config->privacyLevel,
        ]));

        return new Spool($name, self::MAX_BUFFERED);
    }

    /**
     * Upload requests in batches the server accepts, stopping at the first
     * temporary failure.
     *
     * @param string[] $lines JSON-encoded requests
     * @return string[] The requests to try again later
     */
    private function upload(array $lines): array
    {
        foreach (array_chunk($lines, self::MAX_BATCH_SIZE) as $i => $batch) {
            $json = sprintf(
                '{"api_key":%s,"requests":[%s],"framework":%s,"privacy_level":%d}',
                json_encode($this->apiKey, JSON_INVALID_UTF8_SUBSTITUTE),
                implode(',', $batch),
                json_encode($this->framework, JSON_INVALID_UTF8_SUBSTITUTE),
                $this->config->privacyLevel
            );

            if ($this->isTemporaryFailure($this->sendRequest($json))) {
                return array_slice($lines, $i * self::MAX_BATCH_SIZE);
            }
        }

        return [];
    }

    /**
     * Whether the same upload could succeed later. Any other rejection, such as
     * an invalid API key, would only be repeated.
     */
    private function isTemporaryFailure(int $status): bool
    {
        return $status === 0 || $status === 408 || $status === 429 || $status >= 500;
    }

    /**
     * @return int The response status, or 0 if there was no response
     */
    private function sendRequest(string $json): int
    {
        $url = $this->config->getApiEndpoint();

        if (function_exists('curl_init')) {
            return $this->sendWithCurl($url, $json);
        }

        return $this->sendWithStream($url, $json);
    }

    private function sendWithCurl(string $url, string $json): int
    {
        $ch = curl_init($url);
        if ($ch === false) {
            return 0;
        }

        curl_setopt_array($ch, [
            CURLOPT_POST => true,
            CURLOPT_POSTFIELDS => $json,
            CURLOPT_HTTPHEADER => [
                'Content-Type: application/json',
                'Content-Length: ' . strlen($json),
            ],
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => self::POST_TIMEOUT_SECONDS,
            CURLOPT_CONNECTTIMEOUT => self::CONNECT_TIMEOUT_SECONDS,
        ]);

        $succeeded = curl_exec($ch) !== false;
        $status = $succeeded ? (int) curl_getinfo($ch, CURLINFO_RESPONSE_CODE) : 0;
        // Handles are objects freed automatically since PHP 8.0, where curl_close is
        // a no-op (deprecated in 8.5). It is only needed to free the PHP 7 resource.
        if (PHP_VERSION_ID < 80000) {
            curl_close($ch);
        }

        return $status;
    }

    private function sendWithStream(string $url, string $json): int
    {
        $context = stream_context_create([
            'http' => [
                'method' => 'POST',
                'header' => "Content-Type: application/json\r\nContent-Length: " . strlen($json) . "\r\n",
                'content' => $json,
                'timeout' => self::POST_TIMEOUT_SECONDS,
                'ignore_errors' => true,
            ],
        ]);

        $stream = @fopen($url, 'rb', false, $context);
        if ($stream === false) {
            return 0;
        }

        $headers = stream_get_meta_data($stream)['wrapper_data'] ?? [];
        fclose($stream);

        // Redirects add their own status lines, so the last one is the result
        $status = 0;
        foreach ($headers as $header) {
            if (preg_match('/^HTTP\/\S+ (\d{3})/', $header, $match) === 1) {
                $status = (int) $match[1];
            }
        }
        return $status;
    }
}
