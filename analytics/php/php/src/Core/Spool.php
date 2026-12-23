<?php

declare(strict_types=1);

namespace ApiAnalytics\Core;

/**
 * Holds requests in a file shared by every PHP process using the same settings.
 *
 * PHP usually runs one process per web request, so requests kept in memory could
 * never be batched and each web request would need its own upload. The file also
 * records when the last upload was attempted, so that only one process uploads
 * per interval.
 *
 * The first line is a fixed-width header, followed by one JSON-encoded request
 * per line. The file is locked only while it is read or written, never during
 * an upload.
 *
 * @internal
 */
class Spool
{
    private const HEADER_FORMAT = "%010d %010d\n";
    private const HEADER_LENGTH = 22;

    private string $name;
    private int $maxRequests;

    public function __construct(string $name, int $maxRequests)
    {
        $this->name = $name;
        $this->maxRequests = $maxRequests;
    }

    /**
     * Add requests, then take everything out if an upload is due.
     *
     * @param string[] $lines JSON-encoded requests
     * @return string[]|null The requests to upload, oldest first. Empty if no
     *                       upload is due, or null if the file cannot be used.
     */
    public function exchange(array $lines, int $intervalSeconds): ?array
    {
        $file = $this->open();
        if ($file === null) {
            return null;
        }

        try {
            [$lastAttempt, $count] = $this->readHeader($file);
            $now = time();

            // A last attempt in the future means the clock was moved back
            if ($lastAttempt <= $now && $now - $lastAttempt < $intervalSeconds) {
                $lines = array_slice($lines, 0, max(0, $this->maxRequests - $count));
                return $this->append($file, $lines, $lastAttempt, $count) ? [] : null;
            }

            $stored = $this->readLines($file);
            if (!$this->replace($file, [], $now)) {
                return null;
            }
            return array_slice(array_merge($stored, $lines), 0, $this->maxRequests);
        } finally {
            fclose($file); // Also releases the lock
        }
    }

    /**
     * Put back requests that could not be uploaded, ahead of any newer ones.
     *
     * @param string[] $lines JSON-encoded requests
     */
    public function restore(array $lines): bool
    {
        $file = $this->open();
        if ($file === null) {
            return false;
        }

        try {
            [$lastAttempt] = $this->readHeader($file);
            $lines = array_slice(array_merge($lines, $this->readLines($file)), 0, $this->maxRequests);
            return $this->replace($file, $lines, $lastAttempt);
        } finally {
            fclose($file);
        }
    }

    /**
     * @return resource|null The locked file
     */
    private function open()
    {
        $user = function_exists('posix_geteuid') ? posix_geteuid() : null;
        $directory = rtrim(sys_get_temp_dir(), '/\\') . DIRECTORY_SEPARATOR . 'api-analytics'
            . ($user === null ? '' : '-' . $user);

        if (!is_dir($directory)) {
            @mkdir($directory, 0700);
        }
        if (!$this->isPrivate($directory, $user)) {
            return null;
        }

        $file = @fopen($directory . DIRECTORY_SEPARATOR . $this->name, 'c+b');
        if ($file === false) {
            return null;
        }
        if (!flock($file, LOCK_EX)) {
            fclose($file);
            return null;
        }
        return $file;
    }

    /**
     * The requests hold IP addresses and the temporary directory is usually
     * writable by everyone, so refuse a directory that another user could have
     * created or could read.
     */
    private function isPrivate(string $directory, ?int $user): bool
    {
        $stat = @lstat($directory);
        if ($stat === false || ($stat['mode'] & 0170000) !== 0040000) {
            return false;
        }
        if (DIRECTORY_SEPARATOR === '\\') {
            return true; // Windows does not report ownership or permissions here
        }
        return ($stat['mode'] & 0077) === 0 && ($user === null || $stat['uid'] === $user);
    }

    /**
     * @param resource $file
     * @return array{int, int} Time of the last upload attempt, number of requests
     */
    private function readHeader($file): array
    {
        rewind($file);
        $header = (string) fread($file, self::HEADER_LENGTH);
        if (preg_match('/^(\d{10}) (\d{10})\n$/D', $header, $match) !== 1) {
            return [0, 0];
        }
        return [(int) $match[1], (int) $match[2]];
    }

    /**
     * @param resource $file
     * @return string[]
     */
    private function readLines($file): array
    {
        fseek($file, self::HEADER_LENGTH);
        $contents = (string) stream_get_contents($file);
        return $contents === '' ? [] : explode("\n", rtrim($contents, "\n"));
    }

    /**
     * @param resource $file
     * @param string[] $lines
     */
    private function append($file, array $lines, int $lastAttempt, int $count): bool
    {
        if ($lines === []) {
            return true;
        }

        fseek($file, 0, SEEK_END);
        $end = (int) ftell($file);
        if (!$this->write($file, implode("\n", $lines) . "\n")) {
            ftruncate($file, $end); // The disk may be full, so drop the partial line
            return false;
        }

        rewind($file);
        return $this->write($file, sprintf(self::HEADER_FORMAT, $lastAttempt, $count + count($lines)));
    }

    /**
     * @param resource $file
     * @param string[] $lines
     */
    private function replace($file, array $lines, int $lastAttempt): bool
    {
        ftruncate($file, 0);
        rewind($file);
        return $this->write($file, sprintf(self::HEADER_FORMAT, $lastAttempt, 0))
            && $this->append($file, $lines, $lastAttempt, 0);
    }

    /**
     * @param resource $file
     */
    private function write($file, string $data): bool
    {
        return @fwrite($file, $data) === strlen($data) && fflush($file);
    }
}
