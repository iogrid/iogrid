//! Conversion between the crate-public hand-rolled [`crate::DispatchFrame`]
//! enum and the prost-generated `pb::workloads::v1::DispatchFrame` on the
//! wire.
//!
//! Keeping the public enum hand-rolled means the rest of the daemon
//! (`iogrid_core::WorkloadRouter` et al.) doesn't have to depend on a
//! generated module that lives in `OUT_DIR` and that bakes in prost'
//! type-aliasing. The conversion layer is the only place that knows
//! both representations.

use crate::pb::common::v1 as commonv1;
use crate::pb::providers::v1 as provv1;
use crate::pb::workloads::v1 as wlv1;
use crate::{DispatchFrame, Heartbeat};
use chrono::{DateTime, Utc};
use prost_types::Timestamp;

fn workload_type_from_slug(s: &str) -> i32 {
    use commonv1::WorkloadType as W;
    let t = match s {
        "BANDWIDTH" => W::Bandwidth,
        "DOCKER" => W::Docker,
        "GPU" => W::Gpu,
        "IOS_BUILD" => W::IosBuild,
        "ANDROID_BUILD" => W::AndroidBuild,
        "PROGRAM" => W::Program,
        _ => W::Unspecified,
    };
    t as i32
}

fn workload_type_to_slug(v: i32) -> String {
    use commonv1::WorkloadType as W;
    let parsed = W::try_from(v).unwrap_or(W::Unspecified);
    match parsed {
        W::Bandwidth => "BANDWIDTH",
        W::Docker => "DOCKER",
        W::Gpu => "GPU",
        W::IosBuild => "IOS_BUILD",
        W::AndroidBuild => "ANDROID_BUILD",
        W::Program => "PROGRAM",
        W::Unspecified => "UNSPECIFIED",
    }
    .to_string()
}

fn uuid(s: &str) -> commonv1::Uuid {
    commonv1::Uuid {
        value: s.to_string(),
    }
}

fn uuid_string(u: &Option<commonv1::Uuid>) -> String {
    u.as_ref().map(|x| x.value.clone()).unwrap_or_default()
}

fn ts_from_rfc3339(s: &str) -> Option<Timestamp> {
    DateTime::parse_from_rfc3339(s).ok().map(|dt| {
        let utc: DateTime<Utc> = dt.with_timezone(&Utc);
        Timestamp {
            seconds: utc.timestamp(),
            nanos: utc.timestamp_subsec_nanos() as i32,
        }
    })
}

fn ts_to_rfc3339(ts: &Option<Timestamp>) -> String {
    match ts {
        Some(t) => {
            let dt =
                DateTime::<Utc>::from_timestamp(t.seconds, t.nanos as u32).unwrap_or_else(Utc::now);
            dt.to_rfc3339()
        }
        None => String::new(),
    }
}

fn status_slug(v: i32) -> String {
    use wlv1::WorkloadStatus as W;
    let parsed = W::try_from(v).unwrap_or(W::Unspecified);
    match parsed {
        W::Queued => "queued",
        W::Dispatched => "dispatched",
        W::Running => "running",
        W::Succeeded => "succeeded",
        W::Failed => "failed",
        W::TimedOut => "timed_out",
        W::Cancelled => "cancelled",
        W::Rejected => "rejected",
        W::Unspecified => "unspecified",
    }
    .to_string()
}

fn status_from_slug(s: &str) -> i32 {
    use wlv1::WorkloadStatus as W;
    let v = match s {
        "queued" => W::Queued,
        "dispatched" => W::Dispatched,
        "running" => W::Running,
        "succeeded" => W::Succeeded,
        "failed" => W::Failed,
        "timed_out" => W::TimedOut,
        "cancelled" => W::Cancelled,
        "rejected" => W::Rejected,
        _ => W::Unspecified,
    };
    v as i32
}

/// Map the daemon's scheduler-state slug (e.g. `"active"`,
/// `"paused_bandwidth_cap"`, see `state_slug`) to the proto enum the coordinator expects.
fn scheduler_state_from_slug(s: &str) -> i32 {
    use provv1::SchedulerState as S;
    let v = match s {
        "active" => S::Active,
        "paused_bandwidth_cap" => S::PausedBandwidthCap,
        "paused_cpu_cap" => S::PausedCpuCap,
        "paused_memory_cap" => S::PausedMemoryCap,
        "paused_outside_calendar" => S::PausedOutsideCalendar,
        "paused_user_active" => S::PausedUserActive,
        "paused_operations_pause" => S::PausedOperations,
        // The enum has no value for the pause that the owner has set at the machine itself.
        "paused_manually_paused" => S::Unspecified,
        _ => S::Unspecified,
    };
    v as i32
}

/// Convert a daemon-side [`Heartbeat`] into the wire form.
///
/// #311: the prior in-memory test sink ignored the payload entirely, so
/// the coordinator never saw any heartbeat and `providers.last_seen_at`
/// was frozen at `registered_at`. The fields we populate here mirror
/// `iogrid.providers.v1.Heartbeat`: provider_id, scheduler state enum,
/// the usage snapshot (cpu / memory / idle / bandwidth + observed_at),
/// and the monotonic sequence number. `active_duration` is left unset —
/// the scheduler doesn't currently track per-tick active duration; this
/// is a follow-up (it's used only for billing audit on the server, and
/// the proto field is optional).
pub fn heartbeat_to_pb(h: &Heartbeat) -> provv1::Heartbeat {
    let observed_at = ts_from_rfc3339(&h.emitted_at);
    provv1::Heartbeat {
        provider_id: Some(uuid(&h.provider_id)),
        state: scheduler_state_from_slug(&h.state),
        usage: Some(provv1::CurrentUsageSnapshot {
            bandwidth_used_bytes_this_month: h.bandwidth_bytes_this_month,
            cpu_percent: h.cpu_pct as u32,
            memory_percent: h.memory_pct as u32,
            gpu_percent: 0,
            idle_seconds: h.idle_secs.min(u32::MAX as u64) as u32,
            observed_at,
        }),
        sequence: h.sequence,
        active_duration: None,
    }
}

/// Convert a daemon-side [`DispatchFrame`] into the wire form for sending.
pub fn frame_to_pb(f: &DispatchFrame) -> wlv1::DispatchFrame {
    use wlv1::dispatch_frame::Frame;
    let frame = match f {
        DispatchFrame::DaemonHello {
            provider_id,
            eligible_types,
            max_concurrent,
            host_macos_version,
        } => Frame::DaemonHello(wlv1::DaemonHello {
            provider_id: Some(uuid(provider_id)),
            eligible_types: eligible_types
                .iter()
                .map(|s| workload_type_from_slug(s))
                .collect(),
            max_concurrent: *max_concurrent,
            host_macos_version: *host_macos_version,
        }),
        DispatchFrame::CoordinatorHello {
            provider_id,
            accepted_at,
        } => Frame::CoordinatorHello(wlv1::CoordinatorHello {
            provider_id: Some(uuid(provider_id)),
            accepted_at: ts_from_rfc3339(accepted_at),
        }),
        DispatchFrame::Assignment {
            workload_id: _,
            attempt_id,
            workload_type: _,
            deadline_rfc3339,
            dispatch_token,
        } => Frame::Assignment(wlv1::WorkloadAssignment {
            workload: None,
            attempt_id: Some(uuid(attempt_id)),
            deadline: ts_from_rfc3339(deadline_rfc3339),
            dispatch_token: dispatch_token.clone(),
        }),
        DispatchFrame::Update {
            workload_id,
            attempt_id,
            status,
            observed_at_rfc3339,
            note,
            bytes_in,
            bytes_out,
            exit_code,
            logs_s3_key,
            rejection_reason,
        } => Frame::Update(wlv1::WorkloadStatusUpdate {
            workload_id: Some(uuid(workload_id)),
            attempt_id: Some(uuid(attempt_id)),
            status: status_from_slug(status),
            observed_at: ts_from_rfc3339(observed_at_rfc3339),
            note: note.clone().unwrap_or_default(),
            bytes_in: *bytes_in,
            bytes_out: *bytes_out,
            exit_code: *exit_code,
            logs_s3_key: logs_s3_key.clone().unwrap_or_default(),
            artifact_s3_keys: Vec::new(),
            rejection_reason: rejection_reason.clone().unwrap_or_default(),
        }),
        DispatchFrame::Cancel { workload_id } => Frame::CancelWorkloadId(uuid(workload_id)),
        DispatchFrame::Ping { at_rfc3339 } => {
            Frame::Ping(ts_from_rfc3339(at_rfc3339).unwrap_or(Timestamp {
                seconds: 0,
                nanos: 0,
            }))
        }
        DispatchFrame::Drain => Frame::Drain(true),
        DispatchFrame::TunnelOpen {
            attempt_id,
            target_host_port,
        } => Frame::TunnelOpen(wlv1::TunnelOpen {
            attempt_id: Some(uuid(attempt_id)),
            target_host_port: target_host_port.clone(),
        }),
        DispatchFrame::TunnelData {
            attempt_id,
            payload,
        } => Frame::TunnelData(wlv1::TunnelData {
            attempt_id: Some(uuid(attempt_id)),
            payload: payload.clone(),
        }),
        DispatchFrame::TunnelClose { attempt_id, error } => Frame::TunnelClose(wlv1::TunnelClose {
            attempt_id: Some(uuid(attempt_id)),
            error: error.clone(),
        }),
    };
    wlv1::DispatchFrame { frame: Some(frame) }
}

/// Convert a wire-form `DispatchFrame` into the daemon-side enum. Returns
/// `None` if the oneof is unset (which would be a protocol violation).
pub fn frame_from_pb(pb: wlv1::DispatchFrame) -> Option<DispatchFrame> {
    use wlv1::dispatch_frame::Frame;
    Some(match pb.frame? {
        Frame::DaemonHello(dh) => DispatchFrame::DaemonHello {
            provider_id: uuid_string(&dh.provider_id),
            eligible_types: dh
                .eligible_types
                .into_iter()
                .map(workload_type_to_slug)
                .collect(),
            max_concurrent: dh.max_concurrent,
            host_macos_version: dh.host_macos_version,
        },
        Frame::CoordinatorHello(ch) => DispatchFrame::CoordinatorHello {
            provider_id: uuid_string(&ch.provider_id),
            accepted_at: ts_to_rfc3339(&ch.accepted_at),
        },
        Frame::Assignment(a) => {
            let (workload_id, workload_type) = match &a.workload {
                Some(w) => (uuid_string(&w.id), workload_type_to_slug(w.r#type)),
                None => (String::new(), "UNSPECIFIED".to_string()),
            };
            DispatchFrame::Assignment {
                workload_id,
                attempt_id: uuid_string(&a.attempt_id),
                workload_type,
                deadline_rfc3339: ts_to_rfc3339(&a.deadline),
                dispatch_token: a.dispatch_token,
            }
        }
        Frame::Update(u) => DispatchFrame::Update {
            workload_id: uuid_string(&u.workload_id),
            attempt_id: uuid_string(&u.attempt_id),
            status: status_slug(u.status),
            observed_at_rfc3339: ts_to_rfc3339(&u.observed_at),
            note: if u.note.is_empty() {
                None
            } else {
                Some(u.note)
            },
            bytes_in: u.bytes_in,
            bytes_out: u.bytes_out,
            exit_code: u.exit_code,
            logs_s3_key: if u.logs_s3_key.is_empty() {
                None
            } else {
                Some(u.logs_s3_key)
            },
            rejection_reason: if u.rejection_reason.is_empty() {
                None
            } else {
                Some(u.rejection_reason)
            },
        },
        Frame::CancelWorkloadId(c) => DispatchFrame::Cancel {
            workload_id: c.value,
        },
        Frame::Ping(p) => DispatchFrame::Ping {
            at_rfc3339: ts_to_rfc3339(&Some(p)),
        },
        Frame::Drain(_) => DispatchFrame::Drain,
        // PR #228 added these 3 tunnel-byte-pipe variants for the NAT'd-
        // daemon byte-forwarding path; the daemon-side TunnelManager
        // (see core/src/tunnel.rs) consumes them — see iogrid/iogrid#482.
        Frame::TunnelOpen(o) => DispatchFrame::TunnelOpen {
            attempt_id: uuid_string(&o.attempt_id),
            target_host_port: o.target_host_port,
        },
        Frame::TunnelData(d) => DispatchFrame::TunnelData {
            attempt_id: uuid_string(&d.attempt_id),
            payload: d.payload,
        },
        Frame::TunnelClose(c) => DispatchFrame::TunnelClose {
            attempt_id: uuid_string(&c.attempt_id),
            error: c.error,
        },
        #[allow(unreachable_patterns)]
        _ => {
            return None;
        }
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::pb::workloads::v1 as wlv1;

    /// A type that this table does not know becomes "UNSPECIFIED", and the owner's
    /// yes to such builds would never reach the service.
    #[test]
    fn each_type_of_work_keeps_its_name() {
        for slug in [
            "BANDWIDTH",
            "DOCKER",
            "GPU",
            "IOS_BUILD",
            "ANDROID_BUILD",
            "PROGRAM",
        ] {
            assert_eq!(workload_type_to_slug(workload_type_from_slug(slug)), slug);
        }
        assert_eq!(workload_type_from_slug("ANDROID_BUILD"), 5);
        assert_eq!(workload_type_from_slug("PROGRAM"), 6);
        assert_eq!(workload_type_to_slug(7), "UNSPECIFIED");
    }

    /// #737: the host macOS version the daemon advertises must survive the
    /// encode→wire→decode round-trip so workloads-svc can route iOS-build
    /// jobs by it. A regression here silently drops the routing signal.
    #[test]
    fn daemon_hello_round_trips_host_macos_version() {
        let frame = DispatchFrame::DaemonHello {
            provider_id: "55555555-5555-5555-5555-555555555555".into(),
            eligible_types: vec!["BANDWIDTH".into(), "IOS_BUILD".into()],
            max_concurrent: 4,
            host_macos_version: 15,
        };
        let pb = frame_to_pb(&frame);
        // The wire message carries the version verbatim.
        match pb.frame.clone().expect("frame set") {
            wlv1::dispatch_frame::Frame::DaemonHello(ref dh) => {
                assert_eq!(dh.host_macos_version, 15);
            }
            other => panic!("expected DaemonHello, got {other:?}"),
        }
        // And it decodes back unchanged.
        let back = frame_from_pb(pb).expect("frame decodes");
        match back {
            DispatchFrame::DaemonHello {
                host_macos_version, ..
            } => assert_eq!(host_macos_version, 15),
            other => panic!("expected DaemonHello, got {other:?}"),
        }
    }

    /// What the service hears for each reason, by the way that a heartbeat goes. A new reason does not
    /// compile before it stands here.
    #[test]
    fn every_pause_has_its_own_value() {
        use iogrid_scheduler::{PauseReason as R, State};
        use provv1::SchedulerState as S;
        let expected = |reason: &R| match reason {
            R::BandwidthCapReached => (S::PausedBandwidthCap, Some(R::CpuCapReached)),
            R::CpuCapReached => (S::PausedCpuCap, Some(R::MemoryCapReached)),
            R::MemoryCapReached => (S::PausedMemoryCap, Some(R::OutsideCalendarWindow)),
            R::OutsideCalendarWindow => (S::PausedOutsideCalendar, Some(R::UserActive)),
            R::UserActive => (S::PausedUserActive, Some(R::OperationsPause)),
            R::OperationsPause => (S::PausedOperations, Some(R::ManuallyPaused)),
            // The only one without a value of its own.
            R::ManuallyPaused => (S::Unspecified, None),
        };
        let heard = |state: &State| {
            heartbeat_to_pb(&Heartbeat {
                provider_id: String::new(),
                state: crate::state_slug(state),
                cpu_pct: 0,
                memory_pct: 0,
                idle_secs: 0,
                bandwidth_bytes_this_month: 0,
                sequence: 1,
                emitted_at: String::new(),
            })
            .state()
        };
        assert_eq!(heard(&State::Active), S::Active);
        let mut seen = vec![S::Active];
        let mut next = Some(R::BandwidthCapReached);
        while let Some(reason) = next {
            let (value, then) = expected(&reason);
            assert_eq!(heard(&State::Paused(reason.clone())), value, "{reason:?}");
            seen.push(value);
            next = then;
        }
        // And no value of the enum is one that nobody sends.
        for value in (0..).map_while(|n| S::try_from(n).ok()) {
            assert!(seen.contains(&value), "{value:?}");
        }
    }
}
