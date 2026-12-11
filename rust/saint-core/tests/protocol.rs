use saint_core::protocol::{MAX_FRAME_BYTES, handle, serve};
use serde_json::{Value, json};
use std::io::Cursor;
fn request(consumer: &str, command: Value) -> Value {
    json!({"version":1,"request_id":"request-1","consumer":consumer,"command":command})
}
fn response(v: Value) -> Value {
    serde_json::to_value(handle(&serde_json::to_vec(&v).unwrap())).unwrap()
}
#[test]
fn consumers_negotiate_the_same_fail_closed_capabilities() {
    for consumer in ["ghostcto", "herdr"] {
        let r = response(request(consumer, json!({"method":"capabilities"})));
        assert_eq!(r["status"], "ok");
        assert_eq!(r["result"]["ready"], false);
        assert_eq!(r["result"]["capabilities"]["vm_lifecycle"], false);
    }
}
#[test]
fn version_unknown_fields_and_duplicate_fields_are_rejected() {
    let mut v = request("ghostcto", json!({"method":"capabilities"}));
    v["version"] = json!(2);
    assert_eq!(response(v)["code"], "unsupported_version");
    let mut v = request(
        "herdr",
        json!({"method":"status","params":{"session_id":"run","extra":true}}),
    );
    assert_eq!(response(v.clone())["code"], "invalid_request");
    v["command"] = json!({"method":"capabilities","extra":true});
    assert_eq!(response(v)["code"], "invalid_request");
    let r = serde_json::to_value(handle(br#"{"version":1,"version":1,"request_id":"a","consumer":"herdr","command":{"method":"capabilities"}}"#)).unwrap();
    assert_eq!(r["code"], "invalid_request");
}
#[test]
fn mutation_never_claims_to_have_created_or_stopped_a_vm() {
    for method in ["start", "stop", "remove"] {
        let r = response(request(
            "herdr",
            json!({"method":method,"params":{"session_id":"run","operation_id":"operation"}}),
        ));
        assert_eq!(r["code"], "not_ready");
    }
    let r = response(request(
        "ghostcto",
        json!({"method":"create","params":{
            "session_id":"run","operation_id":"create","spec":{"workspace_id":"checkout","image_digest":format!("sha256:{}","a".repeat(64)),"policy_id":"offline","cpu_count":2,"memory_mib":2048,"disk_bytes":1024,"execution_mode":"host_controller_offline_tools"}
        }}),
    ));
    assert_eq!(r["code"], "not_ready");
}
#[test]
fn malformed_secret_input_is_not_echoed_and_frames_are_bounded() {
    for bytes in [
        b"secret invalid json\n".to_vec(),
        vec![b'x'; MAX_FRAME_BYTES + 100],
        vec![0xff, b'\n'],
        b"{}".to_vec(),
    ] {
        let mut output = Vec::new();
        serve(Cursor::new(bytes), &mut output).unwrap();
        let r: Value = serde_json::from_slice(&output).unwrap();
        assert_eq!(r["status"], "error");
        assert!(!String::from_utf8(output).unwrap().contains("secret"));
    }
}
#[test]
fn each_process_consumes_only_one_request() {
    let frame =
        serde_json::to_string(&request("ghostcto", json!({"method":"capabilities"}))).unwrap();
    let mut output = Vec::new();
    serve(Cursor::new(format!("{frame}\n{frame}\n")), &mut output).unwrap();
    assert_eq!(output.iter().filter(|&&b| b == b'\n').count(), 1);
}

#[test]
fn schema_boundaries_require_objects_and_keep_duplicate_rejection() {
    let frames = [
        r#"[1,"a","herdr",{"method":"capabilities"}]"#,
        r#"{"version":1,"request_id":"a","consumer":"herdr","command":["status",{"session_id":"run"}]}"#,
        r#"{"version":1,"request_id":"a","consumer":"herdr","command":{"method":"status","params":["run"]}}"#,
        r#"{"version":1,"request_id":"a","consumer":"herdr","command":{"method":"create","params":{"session_id":"run","operation_id":"op","spec":["checkout","sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","offline",2,2048,1024,"guest_agent"]}}}"#,
        r#"{"version":1,"request_id":"a","consumer":"herdr","command":{"method":"status","params":{"session_id":"run","session_id":"run"}}}"#,
        r#"{"version":1,"request_id":"a","consumer":"herdr","command":{"method":"capabilities","method":"capabilities"}}"#,
    ];
    for frame in frames {
        let result = serde_json::to_value(handle(frame.as_bytes())).unwrap();
        assert_eq!(result["code"], "invalid_request");
    }
}

#[test]
fn exec_argument_arrays_remain_valid_but_not_ready() {
    let r = response(request(
        "herdr",
        json!({"method":"exec","params":{"session_id":"run","operation_id":"op","argv":["git","status"],"stdin":"","timeout_ms":1000,"output_limit_bytes":1024}}),
    ));
    assert_eq!(r["code"], "not_ready");
}
