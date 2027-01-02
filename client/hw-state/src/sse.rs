use alloc::{string::String, vec::Vec};

#[derive(Debug, PartialEq)]
pub(crate) enum Said {
    Frame {
        event: String,
        data: String,
        id: String,
    },
    Retry(u64),
}

#[derive(Default)]
pub(crate) struct Parser {
    line: Vec<u8>,
    after_return: bool,
    event: String,
    data: Vec<String>,
    id: String,
}

impl Parser {
    pub fn feed(&mut self, bytes: &[u8]) -> Vec<Said> {
        let mut said = Vec::new();
        for &byte in bytes {
            let split = byte == b'\n' && self.after_return;
            self.after_return = byte == b'\r';
            match byte {
                _ if split => {}
                b'\n' | b'\r' => {
                    let line = core::mem::take(&mut self.line);
                    said.extend(self.take(&String::from_utf8_lossy(&line)));
                }
                _ => self.line.push(byte),
            }
        }
        said
    }

    fn take(&mut self, line: &str) -> Option<Said> {
        if line.is_empty() {
            let (event, data) = (
                core::mem::take(&mut self.event),
                core::mem::take(&mut self.data),
            );
            let id = self.id.clone();
            return (!data.is_empty()).then(|| Said::Frame {
                event,
                data: data.join("\n"),
                id,
            });
        }
        let (field, value) = line.split_once(':').unwrap_or((line, ""));
        let value = value.strip_prefix(' ').unwrap_or(value);
        match field {
            "data" => self.data.push(value.into()),
            "event" => self.event = value.into(),
            "id" => self.id = value.into(),
            "retry" => return value.parse().ok().map(Said::Retry),
            _ => {}
        }
        None
    }
}
