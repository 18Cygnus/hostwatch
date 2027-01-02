use std::{
    io::{BufRead, BufReader, Write},
    net::TcpListener,
    thread::{self, JoinHandle},
};

use hw_core::Hub;

const ANSWER: &str = include_str!("../../fixtures/hosts.json");
const TOKEN: &str = "hwp_TESTTESTTESTTEST";

fn answering(status: &str, body: &'static str) -> (Hub, JoinHandle<Vec<String>>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let origin = format!("http://{}", listener.local_addr().unwrap());
    let head = format!(
        "HTTP/1.1 {status}\r\ncontent-length: {}\r\n\r\n",
        body.len()
    );
    let request = thread::spawn(move || {
        let (mut stream, _) = listener.accept().unwrap();
        let lines = BufReader::new(&stream).lines().map(Result::unwrap);
        let request = lines.take_while(|line| !line.is_empty()).collect();
        stream.write_all((head + body).as_bytes()).unwrap();
        request
    });
    let hub = Hub::new(origin.parse().unwrap(), TOKEN.to_string().into()).unwrap();
    (hub, request)
}

#[tokio::test]
async fn the_token_reads_the_hosts_and_stays_out_of_debug_output() {
    let (hub, request) = answering("200 OK", ANSWER);
    let page = hub.hosts().await.unwrap();
    assert_eq!(page.items[0].name, "web-1");
    let request = request.join().unwrap();
    assert_eq!(request[0], "GET /api/v1/hosts HTTP/1.1");
    assert!(
        request.contains(&format!("authorization: Bearer {TOKEN}")),
        "{request:?}"
    );
    assert!(!format!("{hub:?}").contains(TOKEN));
}

#[tokio::test]
async fn a_revoked_token_is_an_error_and_not_an_empty_list() {
    let (hub, _) = answering("401 Unauthorized", ANSWER);
    assert_eq!(hub.hosts().await.unwrap_err().status().unwrap(), 401);
}
