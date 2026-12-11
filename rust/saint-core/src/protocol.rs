use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::io::{self, BufRead, Write};

pub const VERSION: u32 = 1;
pub const MAX_FRAME_BYTES: usize = 65_536;

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Request {
    pub version: u32,
    pub request_id: String,
    pub consumer: String,
    pub command: Command,
}

#[derive(Debug, Deserialize)]
#[serde(
    tag = "method",
    content = "params",
    rename_all = "snake_case",
    deny_unknown_fields
)]
pub enum Command {
    Capabilities,
    Create(Create),
    Start(Operation),
    Status(Session),
    Stop(Operation),
    Remove(Operation),
    Reconcile(Session),
    Exec(Execution),
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Create {
    pub session_id: String,
    pub operation_id: String,
    pub spec: Spec,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Spec {
    pub workspace_id: String,
    pub image_digest: String,
    pub policy_id: String,
    pub cpu_count: u32,
    pub memory_mib: u64,
    pub disk_bytes: u64,
    pub execution_mode: ExecutionMode,
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ExecutionMode {
    HostControllerOfflineTools,
    GuestAgent,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Session {
    pub session_id: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Operation {
    pub session_id: String,
    pub operation_id: String,
}

#[derive(Debug, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Execution {
    pub session_id: String,
    pub operation_id: String,
    pub argv: Vec<String>,
    pub stdin: String,
    pub timeout_ms: u32,
    pub output_limit_bytes: u32,
}

#[derive(Debug, Serialize)]
pub struct Response {
    pub version: u32,
    pub request_id: Option<String>,
    #[serde(flatten)]
    pub outcome: Outcome,
}

#[derive(Debug, Serialize)]
#[serde(tag = "status", rename_all = "snake_case")]
pub enum Outcome {
    Ok {
        result: Value,
    },
    Error {
        code: &'static str,
        message: &'static str,
        retryable: bool,
    },
}

fn identifier(value: &str) -> bool {
    !value.is_empty()
        && value.len() <= 64
        && value
            .bytes()
            .all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'-' || c == b'_')
}

fn valid_operation(value: &Operation) -> bool {
    identifier(&value.session_id) && identifier(&value.operation_id)
}

impl Request {
    fn valid(&self) -> bool {
        if !identifier(&self.request_id) || !identifier(&self.consumer) {
            return false;
        }
        match &self.command {
            Command::Capabilities => true,
            Command::Create(c) => {
                let s = &c.spec;
                identifier(&c.session_id)
                    && identifier(&c.operation_id)
                    && identifier(&s.workspace_id)
                    && identifier(&s.policy_id)
                    && s.image_digest.strip_prefix("sha256:").is_some_and(|v| {
                        v.len() == 64
                            && v.bytes()
                                .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
                    })
                    && s.cpu_count > 0
                    && s.memory_mib > 0
                    && s.disk_bytes > 0
            }
            Command::Start(o) | Command::Stop(o) | Command::Remove(o) => valid_operation(o),
            Command::Status(s) | Command::Reconcile(s) => identifier(&s.session_id),
            Command::Exec(e) => {
                identifier(&e.session_id)
                    && identifier(&e.operation_id)
                    && !e.argv.is_empty()
                    && e.argv.len() <= 128
                    && !e.argv[0].is_empty()
                    && e.argv.iter().all(|a| !a.contains('\0'))
                    && !e.stdin.contains('\0')
                    && (1..=3_600_000).contains(&e.timeout_ms)
                    && (1..=16_777_216).contains(&e.output_limit_bytes)
            }
        }
    }
}

fn error(id: Option<String>, code: &'static str, message: &'static str) -> Response {
    Response {
        version: VERSION,
        request_id: id,
        outcome: Outcome::Error {
            code,
            message,
            retryable: false,
        },
    }
}

pub fn handle(frame: &[u8]) -> Response {
    if frame.len() > MAX_FRAME_BYTES {
        return error(None, "frame_too_large", "Request exceeds the frame limit.");
    }
    // Serde structs also accept positional sequences. The wire contract uses
    // objects at every schema boundary, so check shapes before typed decoding.
    // Decode the original bytes below: converting Value into Request would
    // lose duplicate keys and weaken the existing rejection of duplicates.
    let object_shapes = serde_json::from_slice::<Value>(frame).is_ok_and(|v| {
        v.is_object()
            && v.get("command").is_some_and(|command| {
                command.is_object()
                    && command.get("params").is_none_or(|params| {
                        params.is_object() && params.get("spec").is_none_or(Value::is_object)
                    })
            })
    });
    if !object_shapes {
        return error(
            None,
            "invalid_request",
            "Request does not match the protocol schema.",
        );
    }
    let request: Request = match serde_json::from_slice(frame) {
        Ok(value) => value,
        Err(_) => {
            return error(
                None,
                "invalid_request",
                "Request does not match the protocol schema.",
            );
        }
    };
    if !request.valid() {
        return error(None, "invalid_request", "Request contains invalid fields.");
    }
    let id = Some(request.request_id);
    if request.version != VERSION {
        return error(
            id,
            "unsupported_version",
            "Protocol version is not supported.",
        );
    }
    match request.command {
        Command::Capabilities => Response {
            version: VERSION,
            request_id: id,
            outcome: Outcome::Ok {
                result: json!({
                    "core_version": env!("CARGO_PKG_VERSION"), "protocol_versions": [VERSION],
                    "max_frame_bytes": MAX_FRAME_BYTES, "ready": false,
                    "capabilities": {"vm_lifecycle": false, "durable_recovery": false, "bounded_exec": false,
                        "event_replay": false, "workspace_disk_quota": false},
                    "reason": "Runtime adapter and durable journals are not implemented."
                }),
            },
        },
        _ => error(
            id,
            "not_ready",
            "Runtime adapter and durable journals are not implemented.",
        ),
    }
}

pub fn serve(input: impl BufRead, mut output: impl Write) -> io::Result<()> {
    let mut frame = Vec::new();
    let mut limited = std::io::Read::take(input, (MAX_FRAME_BYTES + 1) as u64);
    let size = limited.read_until(b'\n', &mut frame)?;
    let response = if size == 0 || !frame.ends_with(b"\n") && size <= MAX_FRAME_BYTES {
        error(
            None,
            "invalid_frame",
            "Expected one newline-terminated JSON request.",
        )
    } else {
        handle(&frame)
    };
    serde_json::to_writer(&mut output, &response)?;
    output.write_all(b"\n")?;
    output.flush()
}
