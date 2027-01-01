package io.iogrid.vpn.core

import org.junit.Assert.assertEquals
import org.junit.Test

class ProofTest {
    private val on = Report(Phase.ON, "jp-tokyo")
    private val japan = Seen("203.0.113.9", "JP", 212)
    private val ireland = Seen("203.0.113.9", "IE", 2)

    @Test fun `good only when a website sees the country of the place`() {
        assertEquals(Proof.GOOD, Proof.of(on, japan))
        assertEquals(Proof.FAILED, Proof.of(on, ireland))
    }

    @Test fun `open while nobody has answered, and while the tunnel is not on`() {
        assertEquals(Proof.OPEN, Proof.of(on, null))
        assertEquals(Proof.OPEN, Proof.of(on.copy(phase = Phase.MOVING), ireland))
        assertEquals(Proof.OPEN, Proof.of(Report(), ireland))
    }
}
