//! The generated types read and write the canonical proto JSON (lowerCamelCase names, 64-bit
//! integers as strings), the same text `GET /v1/base/info` answers.
use ahto_sdk::ahto::base::v1::{GetInfoResponse, Surface};

#[test]
fn get_info_response_round_trips_through_json() {
    let want = GetInfoResponse {
        version: "v0.3.0".into(),
        api_level: 1,
        capabilities: vec!["identity".into(), "p2p.phone".into(), "version-fields".into()],
        allow_remote: true,
        surfaces: vec![Surface { name: "rest".into(), ..Default::default() }],
        ..Default::default()
    };
    let text = serde_json::to_string(&want).unwrap();
    assert!(text.contains("\"apiLevel\":1"), "{text}");
    assert!(text.contains("\"capabilities\":[\"identity\",\"p2p.phone\",\"version-fields\"]"), "{text}");
    let got: GetInfoResponse = serde_json::from_str(&text).unwrap();
    assert_eq!(got, want);

    // The proto field names (snake_case) read as well, and a missing field is its zero.
    let got: GetInfoResponse = serde_json::from_str(r#"{"version":"v0.2.4","api_level":2,"capabilities":["upgrade"]}"#).unwrap();
    assert_eq!((got.api_level, got.capabilities), (2, vec!["upgrade".to_string()]));
    let old: GetInfoResponse = serde_json::from_str(r#"{"version":"v0.2.4"}"#).unwrap();
    assert_eq!(old.api_level, 0);
}
