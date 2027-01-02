#![no_std]

extern crate alloc;

mod incident;
mod notices;
mod picture;
mod rows;
mod screen;
mod sse;
mod state;
pub mod text;
mod types;
mod wire;

use alloc::{string::String, vec::Vec};

use serde::Deserialize;

pub use incident::{Held, IncidentRow, Now};
pub use notices::{Notice, Subject};
pub use picture::{Connection, Data, Fresh, Incidents, Picture, View};
pub use rows::{DiskRow, EventRow, HostRow, PersonRow, Skew, timeline};
pub use screen::{Part, Parts, Screen};
pub use state::{Clock, Effect, Event, Outcome, State, step};
pub use types::*;
pub use wire::{Answer, Failure, Filter, Lost, Range, Read, Reply, Write};

#[derive(Debug, PartialEq, Deserialize)]
pub struct HostPage {
    pub items: Vec<Host>,
    pub next_cursor: Option<String>,
}
