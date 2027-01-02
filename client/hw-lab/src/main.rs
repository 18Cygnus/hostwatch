use std::env;

use anyhow::{Result, bail};
use hw_lab::{EMAIL, LabHub, PASSWORD, SERVERS, binary};
use tokio::signal::unix::{SignalKind, signal};

#[tokio::main(flavor = "current_thread")]
async fn main() -> Result<()> {
    let arguments: Vec<String> = env::args().skip(1).collect();
    let wanted = match arguments.iter().map(String::as_str).collect::<Vec<_>>()[..] {
        ["hub"] => "latest",
        ["hub", wanted] => wanted,
        _ => bail!("usage: hwc hub [VERSION | latest | main | PATH]"),
    };
    let mut terminated = signal(SignalKind::terminate())?;
    let run = async {
        let hub = LabHub::start(&binary::obtain(wanted)?).await?;
        println!("url       {}", hub.url);
        println!("token     {}", hub.token);
        println!("email     {EMAIL}");
        println!("password  {PASSWORD}");
        println!("servers   {}", SERVERS.join(", "));
        std::future::pending::<Result<()>>().await
    };
    tokio::select! {
        ended = run => ended,
        _ = tokio::signal::ctrl_c() => Ok(()),
        _ = terminated.recv() => Ok(()),
    }
}
