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

    @Test fun `what counts is the country that somebody asked for, not the one that our server says`() {
        val elsewhere = on.copy(place = "ie-dublin", goal = "jp-tokyo")
        assertEquals(Proof.FAILED, Proof.of(elsewhere, ireland))
        assertEquals(Proof.GOOD, Proof.of(elsewhere, japan))
    }

    @Test fun `the address of the phone itself, or an answer beside the tunnel, is no proof`() {
        assertEquals(Proof.FAILED, Proof.of(on.copy(origin = "203.0.113.9"), japan))
        assertEquals(Proof.GOOD, Proof.of(on.copy(origin = "203.0.113.10"), japan))
        assertEquals(Proof.FAILED, Proof.of(on, japan.copy(isCarried = false)))
    }

    @Test fun `protected is one word of many, and only with the proof`() {
        val lost = Report(Phase.MOVING, "jp-tokyo", holds = true)
        for ((state, standing) in listOf(
            (Report() to null) to Standing.OFF,
            (Report(Phase.CONNECTING, "jp-tokyo", isAsked = true) to null) to Standing.BEGINNING,
            // After a kill, and while another computer is looked for.
            (Report(Phase.CONNECTING, "jp-tokyo", holds = true) to null) to Standing.CLOSED,
            (lost to japan) to Standing.CLOSED,
            (lost.copy(isAsked = true) to japan) to Standing.MOVING,
            (lost.copy(isAsked = true, opens = true) to japan) to Standing.CHANGING,
            // The way back after a change that did not work.
            (lost.copy(opens = true) to japan) to Standing.CHANGING,
            (lost.copy(problem = Problem.SHARE_USED) to null) to Standing.HELD,
            (lost.copy(problem = Problem.NOBODY_THERE) to null) to Standing.CLOSED,
            (lost.copy(problem = Problem.OFFLINE) to null) to Standing.OFFLINE,
            (on.copy(problem = Problem.OFFLINE) to japan) to Standing.OFFLINE,
            (on.copy(problem = Problem.NOBODY_THERE) to japan) to Standing.PROTECTED,
            (lost.copy(holds = false) to japan) to Standing.OPEN,
            (lost.copy(holds = false, isAsked = true) to japan) to Standing.OPEN,
            (on to null) to Standing.CHECKING,
            (on to japan) to Standing.PROTECTED,
            (on to ireland) to Standing.FAILED,
            (on.copy(problem = Problem.SILENT) to japan) to Standing.SILENT,
        )) assertEquals(standing, Standing.of(state.first, state.second))
    }

    @Test fun `open while nobody has answered, and while the tunnel is not on`() {
        assertEquals(Proof.OPEN, Proof.of(on, null))
        assertEquals(Proof.OPEN, Proof.of(on.copy(phase = Phase.MOVING), ireland))
        assertEquals(Proof.OPEN, Proof.of(Report(), ireland))
    }
}
