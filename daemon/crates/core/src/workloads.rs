//! What this program does with an order that comes over the stream of the coordinator.
//!
//! It takes none there. Builds of apps and customers' programs come with the answers of a poll
//! (`iogrid_workload_ios::build_poller`), because the edge loses orders on the stream (#705). The bytes of the
//! proxy have a way of their own, see `tunnel`. Everything else is refused by its name, so that nobody waits.

use chrono::Utc;
use iogrid_scheduler::{SchedulerHandle, State as SchedState};
use iogrid_transport::DispatchFrame;
use tokio::sync::mpsc;

/// The orders that belong to a poll. They are on the stream too, and neither run nor refused there: a second
/// run would be a second build of the same attempt, and a refusal has once overtaken the success (#740).
const OF_THE_POLL: [&str; 3] = ["IOS_BUILD", "ANDROID_BUILD", "PROGRAM"];

/// Answers the orders of the stream.
#[derive(Debug)]
pub struct WorkloadRouter {
    /// Outbound channel — daemon → coordinator dispatch frames.
    outbound: mpsc::Sender<DispatchFrame>,
    scheduler: SchedulerHandle,
}

impl WorkloadRouter {
    /// New router.
    pub fn new(outbound: mpsc::Sender<DispatchFrame>, scheduler: SchedulerHandle) -> Self {
        Self {
            outbound,
            scheduler,
        }
    }

    /// Handle a single dispatch frame received from the coordinator.
    pub async fn handle(&self, frame: DispatchFrame) {
        let DispatchFrame::Assignment {
            workload_id,
            attempt_id,
            workload_type,
            ..
        } = frame
        else {
            // A cancel or a drain of something that does not run here. Those for tunnels are
            // answered in `route_frames` before.
            return;
        };
        if OF_THE_POLL.contains(&workload_type.as_str()) {
            return;
        }
        let reason = if matches!(self.scheduler.current(), SchedState::Active) {
            format!("unsupported_workload_type:{workload_type}")
        } else {
            "scheduler_paused".into()
        };
        let _ = self
            .outbound
            .send(DispatchFrame::Update {
                workload_id,
                attempt_id,
                status: "rejected".into(),
                observed_at_rfc3339: Utc::now().to_rfc3339(),
                note: Some(reason.clone()),
                bytes_in: 0,
                bytes_out: 0,
                exit_code: -1,
                logs_s3_key: None,
                rejection_reason: Some(reason),
            })
            .await;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use iogrid_scheduler::SchedulerConfig;

    /// The reason for which an order is refused; `None`: nothing was said.
    async fn refused(paused: bool, workload_type: &str) -> Option<String> {
        let scheduler = SchedulerHandle::new(SchedulerConfig {
            idle_only: false,
            ..Default::default()
        });
        scheduler.set_sensors(iogrid_scheduler::SensorSnapshot {
            idle_secs: u64::MAX,
            ..Default::default()
        });
        scheduler.set_manual_pause(paused);
        let (tx, mut rx) = mpsc::channel(8);
        let router = WorkloadRouter::new(tx, scheduler);
        router
            .handle(DispatchFrame::Assignment {
                workload_id: "w".into(),
                attempt_id: "a".into(),
                workload_type: workload_type.into(),
                deadline_rfc3339: "now".into(),
                dispatch_token: String::new(),
            })
            .await;
        match rx.try_recv().ok()? {
            DispatchFrame::Update {
                workload_id,
                attempt_id,
                status,
                rejection_reason,
                ..
            } => {
                assert_eq!(
                    [&*workload_id, &*attempt_id, &*status],
                    ["w", "a", "rejected"]
                );
                rejection_reason
            }
            other => panic!("expected Update; got {other:?}"),
        }
    }

    // #740: with the scheduler paused there must be no frame at all: no "scheduler_paused"
    // refusal, which would beat the success of the poll.
    #[tokio::test]
    async fn orders_of_the_poll_are_left_to_it() {
        for workload_type in ["IOS_BUILD", "ANDROID_BUILD", "PROGRAM"] {
            for paused in [false, true] {
                assert_eq!(
                    refused(paused, workload_type).await,
                    None,
                    "{workload_type}"
                );
            }
        }
    }

    #[tokio::test]
    async fn everything_else_is_refused_by_its_name() {
        for workload_type in ["DOCKER", "GPU", "WAT"] {
            let reason = refused(false, workload_type).await.unwrap();
            assert_eq!(reason, format!("unsupported_workload_type:{workload_type}"));
        }
    }

    #[tokio::test]
    async fn a_paused_computer_says_so() {
        let reason = refused(true, "DOCKER").await;
        assert_eq!(reason.as_deref(), Some("scheduler_paused"));
    }
}
