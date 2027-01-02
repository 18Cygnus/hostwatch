#![no_std]

extern crate alloc;

use alloc::{string::String, vec::Vec};
use serde::Deserialize;

#[derive(Debug, PartialEq, Deserialize)]
pub struct HostPage {
    pub items: Vec<Host>,
    pub next_cursor: Option<String>,
}

#[derive(Debug, PartialEq, Deserialize)]
pub struct Host {
    pub id: String,
    pub name: String,
    pub status: Status,
}

#[derive(Debug, PartialEq, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Status {
    Ok,
    Warn,
    Crit,
    Pending,
    Paused,
    #[serde(untagged)]
    Unknown(String),
}
