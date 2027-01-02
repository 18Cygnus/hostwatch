use std::{env, path::Path, process};

use anyhow::{Result, bail};
use hw_lab::{EMAIL, LabHub, PASSWORD, SERVERS, binary, compare};
use tokio::signal::unix::{SignalKind, signal};

#[tokio::main(flavor = "current_thread")]
async fn main() -> Result<()> {
    let arguments: Vec<String> = env::args().skip(1).collect();
    let wanted = match arguments.iter().map(String::as_str).collect::<Vec<_>>()[..] {
        ["compare", web, app] => return report(web, app, &compare::RULES),
        ["compare", web, app, "--only", rules] => {
            return report(web, app, &rules.split(',').collect::<Vec<_>>());
        }
        ["hub"] => "latest",
        ["hub", wanted] => wanted,
        _ => bail!(
            "usage: hwc hub [VERSION | latest | main | PATH]\n       hwc compare WEB_DIR APP_DIR [--only RULE,…]"
        ),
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

fn report(web: &str, app: &str, only: &[&str]) -> Result<()> {
    let (table, same) = compare::compare(Path::new(web), Path::new(app), only)?;
    print!("{table}");
    if !same {
        process::exit(1);
    }
    Ok(())
}
