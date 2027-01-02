use std::{collections::HashMap, env::consts::OS, str::FromStr, time::Duration};

use bytes::Bytes;
use hw_state::{Event, Failure, Reply};
use reqwest::{
    Client, ClientBuilder, Method, RequestBuilder, Response,
    header::{
        ACCEPT, CONTENT_TYPE, COOKIE, ETAG, HeaderMap, HeaderName, HeaderValue, IF_NONE_MATCH,
        LOCATION, ORIGIN, RETRY_AFTER, SET_COOKIE,
    },
    redirect, retry,
};
use serde::{Deserialize, Serialize};
use zeroize::Zeroizing;

use crate::{address::Address, fault::Fault, secret::Secret};

const CSRF: HeaderName = HeaderName::from_static("x-csrf-token");
const COOKIES: [&str; 2] = ["__Host-hw_session=", "hw_session="];
const PAGES_KEPT: usize = 20;
const PATIENCE: Duration = Duration::from_secs(30);

pub(crate) struct Link {
    pub address: Address,
    pub cookie: Secret,
    csrf: Secret,
    client: Option<Client>,
    tagged: HashMap<String, (String, String)>,
}

#[derive(Debug)]
pub(crate) struct Got {
    pub reply: Reply,
    pub cookie: Option<Secret>,
    tag: Option<String>,
}

pub(crate) struct Entry {
    pub cookie: Secret,
    pub csrf: Secret,
}

#[derive(Deserialize)]
struct Csrf {
    csrf_token: Option<String>,
}

fn client(address: &Address) -> ClientBuilder {
    let builder = Client::builder()
        .user_agent(format!(
            "hostwatch-desktop/{} ({OS})",
            env!("CARGO_PKG_VERSION")
        ))
        .redirect(redirect::Policy::none())
        .retry(retry::never())
        .referer(false);
    if address.is_plain() {
        builder.no_proxy()
    } else {
        builder
    }
}

fn hidden(secret: &Secret) -> HeaderValue {
    let mut value = HeaderValue::from_str(secret.reveal()).unwrap_or(HeaderValue::from_static(""));
    value.set_sensitive(true);
    value
}

fn csrf_of(body: &str) -> Option<Secret> {
    let found: Csrf = serde_json::from_str(body).ok()?;
    found.csrf_token.map(Secret::from)
}

impl Link {
    pub fn new(address: Address, entry: Entry) -> Self {
        Self {
            address,
            cookie: entry.cookie,
            csrf: entry.csrf,
            client: None,
            tagged: HashMap::new(),
        }
    }

    pub fn use_new_connections(&mut self) {
        self.client = client(&self.address).build().ok();
    }

    fn request(&mut self, method: Method, path: &str) -> Option<RequestBuilder> {
        if self.client.is_none() {
            self.use_new_connections();
        }
        let request = self.client.as_ref()?.request(method, self.address.at(path));
        Some(request.header(COOKIE, hidden(&self.cookie)))
    }

    pub fn read(&mut self, path: &str) -> Option<RequestBuilder> {
        let request = self.request(Method::GET, path)?;
        Some(match self.tagged.get(path) {
            Some((tag, _)) => request.header(IF_NONE_MATCH, tag),
            None => request,
        })
    }

    pub fn write(&mut self, method: &str, path: &str, body: String) -> Option<RequestBuilder> {
        let request = self
            .request(Method::from_str(method).ok()?, path)?
            .header(ORIGIN, self.address.to_string())
            .header(CSRF, hidden(&self.csrf));
        Some(if body.is_empty() {
            request
        } else {
            request.header(CONTENT_TYPE, "application/json").body(body)
        })
    }

    pub fn stream(&mut self, last_event_id: Option<String>) -> Option<RequestBuilder> {
        self.use_new_connections();
        let request = self
            .request(Method::GET, "/api/v1/stream")?
            .header(ACCEPT, "text/event-stream");
        Some(match last_event_id {
            Some(id) => request.header("last-event-id", id),
            None => request,
        })
    }

    pub fn learn(&mut self, path: &str, mut got: Got) -> Reply {
        if path == "/api/v1/me"
            && let Some(csrf) = csrf_of(&got.reply.body)
        {
            self.csrf = csrf;
        }
        match (got.reply.status, got.tag) {
            (200, Some(tag)) => {
                if self.tagged.len() >= PAGES_KEPT {
                    self.tagged.clear();
                }
                let known = (tag, got.reply.body.clone());
                self.tagged.insert(path.into(), known);
            }
            (304, _) => {
                if let Some((_, body)) = self.tagged.get(path) {
                    (got.reply.status, got.reply.body) = (200, body.clone());
                }
            }
            _ => {}
        }
        got.reply
    }
}

fn text<'a>(headers: &'a HeaderMap, name: &HeaderName) -> Option<&'a str> {
    headers.get(name)?.to_str().ok()
}

fn wait(headers: &HeaderMap) -> Option<u64> {
    text(headers, &RETRY_AFTER)?.parse().ok()
}

fn session(headers: &HeaderMap) -> Option<Secret> {
    let cookies = headers.get_all(SET_COOKIE).into_iter();
    let pairs = cookies.filter_map(|cookie| cookie.to_str().ok()?.split(';').next());
    pairs
        .filter(|pair| {
            let value = COOKIES.iter().find_map(|name| pair.strip_prefix(name));
            value.is_some_and(|value| !value.is_empty())
        })
        .last()
        .map(|pair| pair.to_owned().into())
}

fn is_from_the_hub(status: u16, headers: &HeaderMap) -> bool {
    let kind = text(headers, &CONTENT_TYPE).unwrap_or_default();
    kind.contains("json") || matches!(status, 204 | 304 | 429 | 500..)
}

pub(crate) async fn ask(request: RequestBuilder) -> Result<Got, Fault> {
    let answer = request.send().await?;
    let (status, headers) = (answer.status(), answer.headers());
    if status.is_redirection() && status != 304 {
        let onward = text(headers, &LOCATION).and_then(|to| to.parse().ok());
        return Err(Fault::Redirected(onward));
    }
    if !is_from_the_hub(status.as_u16(), headers) {
        return Err(Fault::NotAHub);
    }
    let (tag, cookie, retry_after_seconds) = (
        text(headers, &ETAG).map(str::to_owned),
        session(headers),
        wait(headers),
    );
    Ok(Got {
        reply: Reply {
            status: status.as_u16(),
            retry_after_seconds,
            body: answer.text().await?,
        },
        cookie,
        tag,
    })
}

fn is_stream(answer: &Response) -> bool {
    let kind = text(answer.headers(), &CONTENT_TYPE).unwrap_or_default();
    answer.status() == 200 && kind.starts_with("text/event-stream")
}

pub(crate) async fn listen(conn: u32, request: RequestBuilder, hear: impl Fn(Event)) {
    let (mut status, mut retry_after_seconds) = (None, None);
    if let Ok(mut answer) = request.send().await {
        status = Some(answer.status().as_u16());
        retry_after_seconds = wait(answer.headers());
        if is_stream(&answer) {
            while let Ok(Some(bytes)) = answer.chunk().await {
                let bytes = bytes.to_vec();
                hear(Event::Bytes { conn, bytes });
            }
        }
    }
    hear(Event::StreamEnded {
        conn,
        status,
        retry_after_seconds,
    });
}

fn login_body(email: &str, password: &Secret) -> Option<Bytes> {
    #[derive(Serialize)]
    struct Login<'a> {
        email: &'a str,
        password: &'a str,
    }
    let password = password.reveal();
    let most = 64 + 6 * (email.len() + password.len());
    let mut body = Zeroizing::new(Vec::with_capacity(most));
    serde_json::to_writer(&mut *body, &Login { email, password }).ok()?;
    Some(Bytes::from_owner(body))
}

pub(crate) async fn sign_in(
    address: &Address,
    email: &str,
    password: Secret,
    old: Option<Secret>,
) -> Result<Entry, Fault> {
    #[derive(Deserialize)]
    struct Setup {
        needs_setup: bool,
    }
    let client = client(address).http1_only().timeout(PATIENCE).build()?;
    let found = ask(client.get(address.at("/api/v1/setup/status")))
        .await
        .map_err(|fault| match fault {
            Fault::Redirected(Some(onward)) if onward == *address => Fault::NotAHub,
            other => other,
        })?;
    match serde_json::from_str(&found.reply.body) {
        Ok(Setup { needs_setup: false }) if found.reply.status == 200 => {}
        Ok(Setup { needs_setup: true }) => return Err(Fault::NeedsSetup),
        _ if found.reply.status >= 429 => return Err(refused(&found.reply)),
        _ => return Err(Fault::NotAHub),
    }
    let body = login_body(email, &password).ok_or(Fault::NotAHub)?;
    drop(password);
    let mut request = client
        .post(address.at("/api/v1/auth/login"))
        .header(ORIGIN, address.to_string())
        .header(CONTENT_TYPE, "application/json");
    if let Some(old) = old {
        request = request.header(COOKIE, hidden(&old));
    }
    let Got { reply, cookie, .. } = ask(request.body(body)).await?;
    match (reply.status, cookie, csrf_of(&reply.body)) {
        (200, Some(cookie), Some(csrf)) => Ok(Entry { cookie, csrf }),
        (200, ..) => Err(Fault::NotAHub),
        _ => Err(refused(&reply)),
    }
}

fn refused(reply: &Reply) -> Fault {
    let failure = Failure::of(reply, true);
    match (reply.status, failure.code.as_str()) {
        (401, "invalid_credentials") => Fault::WrongPassword,
        (403, "origin_mismatch") => Fault::WrongAddress,
        (429, _) => Fault::Wait {
            seconds: failure.retry_after_seconds.unwrap_or(60),
        },
        _ => Fault::Said(failure.message),
    }
}
