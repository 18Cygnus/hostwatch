pub mod binary;
pub mod compare;

use std::{
    fs::{self, File},
    net::TcpListener,
    path::Path,
    process::{Child, Command, Stdio},
    time::{Duration, Instant},
};

use anyhow::{Context, Result, ensure};
use hw_core::Hub;
use hw_state::{HostPage, Status};
use reqwest::{
    Client,
    header::{COOKIE, HeaderMap, ORIGIN, SET_COOKIE},
};
use serde_json::{Value, json};
use tempfile::TempDir;
use tokio::time::sleep;

pub const EMAIL: &str = "lab@example.test";
pub const PASSWORD: &str = "TESTTESTTEST-not-a-secret";
pub const SERVERS: [&str; 3] = ["web-1", "db-1", "backup-1"];

pub struct LabHub {
    pub url: String,
    pub token: String,
    _processes: Processes,
    _folder: TempDir,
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

struct Admin {
    client: Client,
    api: String,
    headers: HeaderMap,
}

impl Admin {
    async fn send(&self, path: &str, body: Value) -> Result<(HeaderMap, Value)> {
        let request = self.client.post(format!("{}{path}", self.api));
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

    async fn post(&self, path: &str, body: Value) -> Result<Value> {
        Ok(self.send(path, body).await?.1)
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
        let login = json!({ "email": EMAIL, "password": PASSWORD });
        let (headers, session) = self.send("/auth/login", login).await?;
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

async fn wait_until(hub: &Hub, ready: impl Fn(&HostPage) -> bool) -> Result<HostPage> {
    let start = Instant::now();
    loop {
        let page = hub.hosts().await?;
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

impl LabHub {
    pub async fn start(binary: &Path) -> Result<Self> {
        let folder = tempfile::tempdir()?;
        let at = |name: &str| folder.path().join(name);
        let mut processes = Processes(Vec::new());
        let address = TcpListener::bind("127.0.0.1:0")?.local_addr()?.to_string();
        let url = format!("http://{address}");

        let mut hub = dies_with_the_lab(binary);
        hub.args(["hub", "--listen", &address, "--public-url", &url]);
        hub.arg("--data-dir")
            .arg(at("data"))
            .arg("--config-dir")
            .arg(at("config"));
        processes.start(&mut hub, &at("hub.log"))?;
        let code = setup_code(&at("hub.log")).await?;

        let client = Client::builder().timeout(Duration::from_secs(10)).build()?;
        let mut admin = Admin {
            client,
            api: format!("{url}/api/v1"),
            headers: HeaderMap::new(),
        };
        admin.set_up(&code, &url).await?;
        let token = admin
            .post("/me/tokens", json!({ "name": "desktop", "scope": "write" }))
            .await?;
        let token = string_at(&token, "/secret")?.to_string();

        for server in SERVERS {
            let enrollment = admin.post("/enrollment-tokens", json!({})).await?;
            let mut agent = dies_with_the_lab(binary);
            agent.args([
                "agent",
                "run",
                "-allow-insecure-http",
                "-interval",
                "10",
                "-hub",
                &url,
                "-name",
                server,
            ]);
            agent.arg("-creds-file").arg(at(&format!("{server}.json")));
            agent.env("HW_TOKEN", string_at(&enrollment, "/secret")?);
            processes.start(&mut agent, &at(&format!("{server}.log")))?;
        }

        let client = Hub::new(url.parse()?, token.clone().into())?;
        let page = wait_until(&client, |page| page.items.len() == SERVERS.len()).await?;
        let web = page.items.iter().find(|host| host.name == SERVERS[0]);
        let channel = json!({
            "name": "Nowhere",
            "type": "webhook",
            "config": { "url": "https://lab.invalid/hook" },
        });
        let channel = admin.post("/channels", channel).await?;
        let rule = json!({
            "name": "Disk in use",
            "kind": "metric_threshold",
            "urgency": "wake",
            "for_seconds": 0,
            "channel_ids": [string_at(&channel, "/id")?],
            "params": { "metric": "disk", "operator": "above", "threshold": 1 },
            "scope": { "type": "host", "id": web.context("no web-1")?.id },
        });
        admin.post("/alert-rules", rule).await?;
        wait_until(&client, |page| {
            page.items.iter().any(|host| host.status == Status::Crit)
        })
        .await?;
        Ok(Self {
            url,
            token,
            _processes: processes,
            _folder: folder,
        })
    }
}
