<?php

declare(strict_types=1);

namespace ApiAnalytics\Core\Tests;

use ApiAnalytics\Core\Spool;
use PHPUnit\Framework\TestCase;

class SpoolTest extends TestCase
{
    private string $name;

    protected function setUp(): void
    {
        $this->name = 'test-' . bin2hex(random_bytes(8));
    }

    protected function tearDown(): void
    {
        foreach (glob(sys_get_temp_dir() . '/api-analytics*/' . $this->name) ?: [] as $file) {
            unlink($file);
        }
    }

    public function testFirstExchangeIsDue(): void
    {
        $this->assertSame(['1'], $this->spool()->exchange(['1'], 60));
    }

    public function testRequestsFromOtherProcessesAreHeldUntilDue(): void
    {
        $this->spool()->exchange(['1'], 60);

        // Each web request has its own instance
        $this->assertSame([], $this->spool()->exchange(['2'], 60));
        $this->assertSame([], $this->spool()->exchange(['3', '4'], 60));

        $this->assertSame(['2', '3', '4', '5'], $this->spool()->exchange(['5'], 0));
        $this->assertSame([], $this->spool()->exchange([], 0));
    }

    public function testRestoredRequestsComeFirstAndWaitForTheNextInterval(): void
    {
        $unsent = $this->spool()->exchange(['1', '2'], 60);
        $this->spool()->exchange(['3'], 60);

        $this->assertTrue($this->spool()->restore($unsent));

        $this->assertSame([], $this->spool()->exchange(['4'], 60));
        $this->assertSame(['1', '2', '3', '4'], $this->spool()->exchange([], 0));
    }

    public function testNewestRequestsAreRefusedWhenFull(): void
    {
        $this->spool(3)->exchange([], 60);
        $this->spool(3)->exchange(['1', '2'], 60);
        $this->spool(3)->exchange(['3', '4'], 60);
        $this->spool(3)->exchange(['5'], 60);

        $this->assertSame(['1', '2', '3'], $this->spool(3)->exchange([], 0));
    }

    private function spool(int $maxRequests = 100): Spool
    {
        return new Spool($this->name, $maxRequests);
    }
}
