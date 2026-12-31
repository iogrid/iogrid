//! What this program says of itself to the job of root on Linux (docs/adr/0029). On a Mac the
//! control socket does that.

use std::io;
use std::path::Path;
use std::sync::Arc;
use std::time::Duration;

use iogrid_platform_linux::answer::SOCKET;
use tokio::io::AsyncWriteExt;
use tokio::net::UnixListener;

use crate::program::Program;

/// The socket is a file in the state folder, because every account can take a name without a file.
/// The one of the last run is still there.
pub fn listen(state_dir: &Path) -> io::Result<UnixListener> {
    let socket = state_dir.join(SOCKET);
    match std::fs::remove_file(&socket) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => Err(e),
        _ => UnixListener::bind(socket),
    }
}

/// One line for everybody who calls, until this future is dropped.
pub async fn serve(listener: UnixListener, program: Arc<Program>) {
    loop {
        match listener.accept().await {
            Ok((mut call, _)) => {
                let itself = serde_json::to_string(&program.itself()).unwrap_or_default();
                // So short a line fits into the socket whether somebody reads it or not.
                let _ = call.write_all(format!("{itself}\n").as_bytes()).await;
            }
            Err(e) => {
                tracing::warn!(error = %e, "root cannot ask this program how it is");
                tokio::time::sleep(Duration::from_secs(1)).await;
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::renewal::Renewal;

    #[tokio::test(flavor = "multi_thread")]
    async fn root_hears_how_this_program_is() {
        let state = tempfile::tempdir().unwrap();
        let program = Arc::new(Program::new(Arc::new(Renewal::new(Arc::default()))));
        // Twice: what the last one has left there is in nobody's way.
        for _ in 0..2 {
            let runs = tokio::spawn(serve(listen(state.path()).unwrap(), program.clone()));
            let socket = state.path().join(SOCKET);
            let me = std::env::current_exe().unwrap();
            let ask = move || iogrid_platform_linux::answer::ask(&socket, &me);
            let line = tokio::task::spawn_blocking(ask).await.unwrap().unwrap();
            // What the job of an older version wants to read.
            let said: iogrid_update::Program = serde_json::from_str(&line).unwrap();
            assert_eq!(said.version, env!("CARGO_PKG_VERSION"));
            assert!(!said.reached && !said.away);
            runs.abort();
        }
    }
}
