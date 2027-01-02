pub mod binary;

use std::{
    fs::{self, File},
    io::Write,
    net::{TcpListener, UdpSocket},
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    time::{Duration, Instant},
};

use anyhow::{Context, Result, ensure};
use hw_state::{HostPage, Status};
use reqwest::{
    Client, Method,
    header::{COOKIE, HeaderMap, ORIGIN, SET_COOKIE},
};
use serde_json::{Value, json};
use tempfile::TempDir;
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    time::sleep,
};

pub const EMAIL: &str = "lab@example.test";
pub const PASSWORD: &str = "TESTTESTTEST-not-a-secret";
pub const SERVERS: [&str; 3] = ["web-1", "db-1", "backup-1"];

pub struct LabHub {
    pub url: String,
    pub token: String,
    pub admin: Admin,
    channel: String,
    binary: PathBuf,
    processes: Processes,
    folder: TempDir,
}

struct Processes(Vec<Child>);

impl Drop for Processes {
    fn drop(&mut self) {
        for process in &mut self.0 {
            let _ = process.kill();
            let _ = process.wait();
        }
    }
}

impl Processes {
    fn start(&mut self, command: &mut Command, log: &Path) -> Result<()> {
        let log = File::create(log)?;
        command
            .stdin(Stdio::null())
            .stdout(log.try_clone()?)
            .stderr(log);
        self.0
            .push(command.spawn().with_context(|| format!("{command:?}"))?);
        Ok(())
    }
}

fn dies_with_the_lab(binary: &Path) -> Command {
    let mut command = Command::new("setpriv");
    command.env_clear();
    command.args(["--pdeathsig", "KILL"]).arg(binary);
    command
}

pub struct Admin {
    client: Client,
    api: String,
    headers: HeaderMap,
}

impl Admin {
    async fn send(&self, method: Method, path: &str, body: Value) -> Result<(HeaderMap, Value)> {
        let request = self.client.request(method, format!("{}{path}", self.api));
        let answer = request
            .headers(self.headers.clone())
            .json(&body)
            .send()
            .await?;
        let (status, headers, body) = (
            answer.status(),
            answer.headers().clone(),
            answer.text().await?,
        );
        ensure!(status.is_success(), "{path} answers {status}: {body}");
        Ok((headers, serde_json::from_str(&body).unwrap_or_default()))
    }

    pub async fn get(&self, path: &str) -> Result<Value> {
        Ok(self.send(Method::GET, path, Value::Null).await?.1)
    }

    pub async fn post(&self, path: &str, body: Value) -> Result<Value> {
        Ok(self.send(Method::POST, path, body).await?.1)
    }

    pub async fn patch(&self, path: &str, body: Value) -> Result<Value> {
        Ok(self.send(Method::PATCH, path, body).await?.1)
    }

    async fn set_up(&mut self, setup_code: &str, url: &str) -> Result<()> {
        self.headers.insert(ORIGIN, url.parse()?);
        self.post("/setup/recovery-key", json!({ "setup_code": setup_code }))
            .await?;
        let owner = json!({
            "setup_code": setup_code,
            "recovery_key_saved": true,
            "email": EMAIL,
            "display_name": "Lab",
            "password": PASSWORD,
            "public_url": url,
            "timezone": "UTC",
        });
        self.post("/setup/bootstrap", owner).await?;
        self.sign_in(EMAIL, PASSWORD).await
    }

    pub async fn sign_in(&mut self, email: &str, password: &str) -> Result<()> {
        let login = json!({ "email": email, "password": password });
        let (headers, session) = self.send(Method::POST, "/auth/login", login).await?;
        let cookie = headers
            .get(SET_COOKIE)
            .context("login sets no cookie")?
            .to_str()?;
        self.headers.insert(
            COOKIE,
            cookie.split(';').next().unwrap_or_default().parse()?,
        );
        self.headers
            .insert("x-csrf-token", string_at(&session, "/csrf_token")?.parse()?);
        Ok(())
    }
}

fn string_at<'a>(answer: &'a Value, pointer: &str) -> Result<&'a str> {
    let found = answer.pointer(pointer).and_then(Value::as_str);
    found.with_context(|| format!("no {pointer} in {answer}"))
}

async fn setup_code(log: &Path) -> Result<String> {
    let start = Instant::now();
    loop {
        let text = fs::read_to_string(log)?;
        if let Some((_, rest)) = text.split_once("setup_code=")
            && let Some((code, _)) = rest.split_once(char::is_whitespace)
        {
            return Ok(code.into());
        }
        ensure!(
            start.elapsed() < Duration::from_secs(20),
            "the hub gives no setup code:\n{text}"
        );
        sleep(Duration::from_millis(50)).await;
    }
}

async fn wait_until(admin: &Admin, ready: impl Fn(&HostPage) -> bool) -> Result<HostPage> {
    let start = Instant::now();
    loop {
        let page: HostPage = serde_json::from_value(admin.get("/hosts").await?)?;
        if ready(&page) {
            return Ok(page);
        }
        ensure!(
            start.elapsed() < Duration::from_secs(40),
            "the sample data is not complete: {page:?}"
        );
        sleep(Duration::from_millis(200)).await;
    }
}

async fn believing_everything() -> Result<String> {
    let probe = UdpSocket::bind("0.0.0.0:0")?;
    probe.connect("192.0.2.1:9")?;
    let listener = tokio::net::TcpListener::bind((probe.local_addr()?.ip(), 0)).await?;
    let url = format!("http://{}/hook", listener.local_addr()?);
    tokio::spawn(async move {
        while let Ok((mut stream, _)) = listener.accept().await {
            tokio::spawn(async move {
                let answer = b"HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n";
                stream.read(&mut [0; 65_536]).await?;
                stream.write_all(answer).await
            });
        }
    });
    Ok(url)
}

impl LabHub {
    pub async fn start(binary: &Path) -> Result<Self> {
        let folder = tempfile::tempdir()?;
        let address = TcpListener::bind("127.0.0.1:0")?.local_addr()?;
        let url = format!("http://{address}");
        let mut lab = Self {
            admin: Admin {
                client: Client::builder().timeout(Duration::from_secs(10)).build()?,
                api: format!("{url}/api/v1"),
                headers: HeaderMap::new(),
            },
            url: url.clone(),
            token: String::new(),
            channel: String::new(),
            binary: binary.into(),
            processes: Processes(Vec::new()),
            folder,
        };
        lab.start_hub()?;
        let code = setup_code(&lab.folder.path().join("hub.log")).await?;
        lab.admin.set_up(&code, &url).await?;
        let token = json!({ "name": "desktop", "scope": "write" });
        let token = lab.admin.post("/me/tokens", token).await?;
        lab.token = string_at(&token, "/secret")?.into();
        for server in SERVERS {
            lab.start_agent(server).await?;
        }
        wait_until(&lab.admin, |page| page.items.len() == SERVERS.len()).await?;

        let settings = json!({ "allow_private_targets": true, "group_wait_seconds": 0 });
        lab.admin.patch("/hub/settings", settings).await?;
        let channel = json!({
            "name": "Everything arrives",
            "type": "webhook",
            "config": { "url": believing_everything().await? },
        });
        let channel = lab.admin.post("/channels", channel).await?;
        lab.channel = string_at(&channel, "/id")?.into();
        lab.open_incident(SERVERS[0]).await?;
        Ok(lab)
    }

    fn hub(&self, command: &[&str]) -> Command {
        let mut hub = dies_with_the_lab(&self.binary);
        let at = |name: &str| self.folder.path().join(name);
        hub.args(command)
            .arg("--data-dir")
            .arg(at("data"))
            .arg("--config-dir")
            .arg(at("config"));
        hub
    }

    pub fn start_hub(&mut self) -> Result<()> {
        let address = self.url.trim_start_matches("http://");
        let command = ["hub", "--listen", address, "--public-url", &self.url];
        let (mut hub, log) = (self.hub(&command), self.folder.path().join("hub.log"));
        self.processes.start(&mut hub, &log)?;
        self.processes.0.rotate_right(1);
        Ok(())
    }

    pub fn stop_hub(&mut self) -> Result<()> {
        let mut hub = self.processes.0.remove(0);
        hub.kill()?;
        hub.wait()?;
        Ok(())
    }

    pub fn reset_password(&self, password: &str) -> Result<()> {
        let mut reset = self.hub(&["user", "reset-password", "--email", EMAIL]);
        let mut reset = reset.stdin(Stdio::piped()).spawn()?;
        let input = reset.stdin.as_mut().context("no input")?;
        writeln!(input, "{password}")?;
        ensure!(reset.wait()?.success(), "the password was not reset");
        Ok(())
    }

    async fn start_agent(&mut self, server: &str) -> Result<()> {
        let enrollment = self.admin.post("/enrollment-tokens", json!({})).await?;
        let at = |name: String| self.folder.path().join(name);
        let (log, credentials) = (at(format!("{server}.log")), at(format!("{server}.json")));
        let mut agent = dies_with_the_lab(&self.binary);
        agent.args([
            "agent",
            "run",
            "-allow-insecure-http",
            "-interval",
            "10",
            "-hub",
            &self.url,
            "-name",
            server,
        ]);
        agent.arg("-creds-file").arg(credentials);
        agent.env("HW_TOKEN", string_at(&enrollment, "/secret")?);
        self.processes.start(&mut agent, &log)
    }

    pub async fn open_incident(&self, server: &str) -> Result<()> {
        let named = |page: &HostPage| {
            let host = page.items.iter().find(|host| host.name == server)?;
            Some((host.id.clone(), host.status.clone()))
        };
        let page = wait_until(&self.admin, |page| named(page).is_some()).await?;
        let rule = json!({
            "name": "Disk in use",
            "kind": "metric_threshold",
            "urgency": "wake",
            "for_seconds": 0,
            "channel_ids": [self.channel],
            "params": { "metric": "disk", "operator": "above", "threshold": 1 },
            "scope": { "type": "host", "id": named(&page).context("no such server")?.0 },
        });
        self.admin.post("/alert-rules", rule).await?;
        wait_until(&self.admin, |page| {
            named(page).is_some_and(|(_, status)| status == Status::Crit)
        })
        .await?;
        Ok(())
    }
}
