//! A computer with a real line and made-up programs, for the test of both ends together
//! (`coordinator/services/build-gateway/cmd/program-gateway/line_integration_test.go`). It is in no release.
//!
//! `made-up-computer <address> <run>...`, with the credential in `LINE_AUTHORIZATION`. Each run is ready on
//! port 8080. It prints `up` and `down` for its line, and `over` when it opens none any more. It ends with its
//! input. With `DIRECT` in the environment it also has the direct way.

use std::sync::Arc;
use std::time::Duration;

use iogrid_direct::{Config, Home};
use iogrid_workload_program::made_up::MadeUp;
use iogrid_workload_program::{Door, OpenDoor, Order, Place};
use tokio::io::AsyncReadExt;
use tokio::sync::watch;

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_writer(std::io::stderr)
        .with_env_filter(tracing_subscriber::EnvFilter::from_default_env())
        .init();
    let mut arguments = std::env::args().skip(1);
    let address = arguments.next().expect("the address");
    let authorization = std::env::var("LINE_AUTHORIZATION")
        .expect("LINE_AUTHORIZATION")
        .parse()
        .expect("a header");
    let place = Arc::new(MadeUp::new(Duration::ZERO));
    for run in arguments {
        let order: Order = serde_json::from_value(serde_json::json!({
            "run_id": run, "program_id": "p", "copy": 1, "image": "web", "processor": "amd64", "cpus": 1,
            "memory_mib": 512, "card_memory_mib": 0, "ends_after_secs": 0, "port": 8080,
        }))
        .expect("a run has 32 hex digits");
        place.start(&order).await.expect("a made-up start");
    }
    let door = Arc::new(OpenDoor {
        place,
        port: Box::new(|_| Some(8080)),
    });
    let door: Arc<dyn Door> = if std::env::var_os("DIRECT").is_some() {
        let config = Config {
            ask_router: false,
            ..Config::default()
        };
        let home = Home::start(door, config);
        home.expect("a socket").beside()
    } else {
        door
    };
    let (up, mut stands) = watch::channel(false);
    let says = tokio::spawn(async move {
        while stands.changed().await.is_ok() {
            println!("{}", if *stands.borrow() { "up" } else { "down" });
        }
    });
    let (end, ends) = watch::channel(false);
    tokio::spawn(async move {
        let _ = tokio::io::stdin().read_to_end(&mut Vec::new()).await;
        let _ = end.send(true);
    });
    iogrid_line::keep_open(address, authorization, door, up, ends).await;
    // `up` is gone with it, so this ends after its last word.
    let _ = says.await;
    println!("over");
}
