//! An install that replaces the daemon's binary on disk must not break worker spawns: the
//! running daemon execs its own image, not the (now deleted) path it was launched from.
use std::io::{BufRead, BufReader, Write};
use std::os::unix::net::UnixStream;
use std::path::Path;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use serde_json::{json, Value};

struct Daemon(Child);

impl Drop for Daemon {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
    }
}

fn connect(socket: &Path) -> UnixStream {
    let deadline = Instant::now() + Duration::from_secs(10);
    loop {
        match UnixStream::connect(socket) {
            Ok(stream) => return stream,
            Err(error) => assert!(Instant::now() < deadline, "connect supervisor: {error}"),
        }
        std::thread::sleep(Duration::from_millis(20));
    }
}

#[cfg(target_os = "linux")]
#[test]
fn a_daemon_whose_binary_was_replaced_still_creates_sessions() {
    let dir = tempfile::TempDir::new().expect("temp dir");
    let agent_dir = dir.path().join("agent");
    std::fs::create_dir_all(&agent_dir).expect("agent dir");
    let installed = dir.path().join("bh-daemon");
    std::fs::copy(env!("CARGO_BIN_EXE_bh-daemon"), &installed).expect("install binary");
    let socket = dir.path().join("d.sock");
    let _daemon = Daemon(
        Command::new(&installed)
            .args(["supervisor", "--socket"])
            .arg(&socket)
            .arg("--agent-dir")
            .arg(&agent_dir)
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn supervisor"),
    );
    let stream = connect(&socket);

    // The installer's replace: write a new file beside the old one, rename it over.
    let staged = dir.path().join("bh-daemon.new");
    std::fs::copy(env!("CARGO_BIN_EXE_bh-daemon"), &staged).expect("stage binary");
    std::fs::rename(&staged, &installed).expect("replace binary");

    let mut writer = stream.try_clone().expect("clone socket");
    let mut reader = BufReader::new(stream);
    let mut line = String::new();
    reader.read_line(&mut line).expect("hello");
    let create = json!({
        "type": "command", "id": "c1",
        "protocol": { "name": "beehive.daemon", "version": 7 },
        "command": { "type": "create", "config": { "cwd": dir.path() } },
    });
    writeln!(writer, "{create}").expect("send create");
    let create_response = loop {
        line.clear();
        reader.read_line(&mut line).expect("read response");
        let frame: Value = serde_json::from_str(line.trim()).expect("parse frame");
        if frame["id"] == "c1" {
            break frame;
        }
    };
    assert_eq!(create_response["success"], true, "{create_response}");
    let active_session_id = create_response["data"]["activeSessionId"].clone();

    // A draft session only spawns its worker on attach.
    let attach = json!({
        "type": "command", "id": "a1",
        "protocol": { "name": "beehive.daemon", "version": 7 },
        "command": { "type": "attach", "activeSessionId": active_session_id,
                     "capabilities": ["attach_snapshot", "event_sequence", "slim_attach"] },
    });
    writeln!(writer, "{attach}").expect("send attach");
    let attach_response = loop {
        line.clear();
        reader.read_line(&mut line).expect("read response");
        let frame: Value = serde_json::from_str(line.trim()).expect("parse frame");
        if frame["id"] == "a1" {
            break frame;
        }
    };
    assert_eq!(attach_response["success"], true, "{attach_response}");
}
