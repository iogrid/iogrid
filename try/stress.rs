
/// For evidence only: the door and whoever asks, as fast as they can, each time with a name of its own.
#[cfg(all(test, windows))]
mod again_and_again {
    use super::*;
    use crate::renewal::Renewal;
    use std::sync::atomic::{AtomicUsize, Ordering::SeqCst};
    use std::time::Instant;

    static DOORS: AtomicUsize = AtomicUsize::new(0);
    static HEARD: AtomicUsize = AtomicUsize::new(0);
    static NONE: AtomicUsize = AtomicUsize::new(0);
    static EMPTY: AtomicUsize = AtomicUsize::new(0);

    #[tokio::test(flavor = "multi_thread", worker_threads = 4)]
    #[ignore]
    async fn door() {
        let until = Instant::now() + Duration::from_secs(15);
        let program = Arc::new(Program::new(Arc::new(Renewal::new(Arc::default()))));
        let me = std::process::id();
        let mut all = Vec::new();
        for slot in 0..6 {
            let program = program.clone();
            all.push(tokio::spawn(async move {
                let mut n = 0;
                while Instant::now() < until {
                    n += 1;
                    let name = format!(r"\\.\pipe\iogridd-test-{me}-{slot}-{n}");
                    let door = Door::at(name.clone()).unwrap();
                    DOORS.fetch_add(1, SeqCst);
                    let runs = tokio::spawn(serve(door, program.clone()));
                    for _ in 0..3 {
                        let name = name.clone();
                        let ask = move || iogrid_platform_windows::answer::ask_at(&name, me);
                        match tokio::task::spawn_blocking(ask).await.unwrap() {
                            None => NONE.fetch_add(1, SeqCst),
                            Some(line) if line.is_empty() => EMPTY.fetch_add(1, SeqCst),
                            Some(_) => HEARD.fetch_add(1, SeqCst),
                        };
                    }
                    runs.abort();
                    let _ = runs.await;
                }
            }));
        }
        for one in all {
            one.await.unwrap();
        }
        println!("doors {DOORS:?} heard {HEARD:?} none {NONE:?} empty {EMPTY:?}");
    }
}
