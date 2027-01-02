use std::{fmt, net::IpAddr, str::FromStr};

use reqwest::Url;

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Address(Url);

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum AddressFault {
    Empty,
    Unreadable,
    HasPassword,
    PlainHttp,
}

impl AddressFault {
    pub fn says(self) -> &'static str {
        match self {
            Self::Empty => "Enter the address of your hub.",
            Self::Unreadable => {
                "That is not an address. It looks like https://hub.example.net or http://192.168.1.5:8080."
            }
            Self::HasPassword => "Leave the name and password out of the address.",
            Self::PlainHttp => {
                "Over http:// your password would travel unencrypted. Use https://, or the IP address of the hub on your own network."
            }
        }
    }
}

fn ip_of(url: &Url) -> Option<IpAddr> {
    let host = url.host_str()?.trim_matches(['[', ']']);
    Some(host.parse::<IpAddr>().ok()?.to_canonical())
}

fn is_loopback(url: &Url) -> bool {
    url.host_str() == Some("localhost") || ip_of(url).is_some_and(|ip| ip.is_loopback())
}

fn is_private(url: &Url) -> bool {
    match ip_of(url) {
        Some(IpAddr::V4(ip)) => {
            let [first, second, ..] = ip.octets();
            ip.is_private() || first == 100 && (64..128).contains(&second)
        }
        Some(IpAddr::V6(ip)) => ip.is_unique_local(),
        None => false,
    }
}

impl FromStr for Address {
    type Err = AddressFault;

    fn from_str(typed: &str) -> Result<Self, AddressFault> {
        let typed = typed.trim();
        if typed.is_empty() {
            return Err(AddressFault::Empty);
        }
        let parsed = if typed.contains("://") {
            Url::parse(typed)
        } else {
            Url::parse(&format!("https://{typed}"))
        };
        let url = parsed.map_err(|_| AddressFault::Unreadable)?;
        if !url.username().is_empty() || url.password().is_some() {
            return Err(AddressFault::HasPassword);
        }
        match url.scheme() {
            "https" => {}
            "http" if is_loopback(&url) || is_private(&url) => {}
            "http" => return Err(AddressFault::PlainHttp),
            _ => return Err(AddressFault::Unreadable),
        }
        let origin = url.origin().ascii_serialization();
        Url::parse(&origin)
            .map(Self)
            .map_err(|_| AddressFault::Unreadable)
    }
}

impl Address {
    pub fn is_plain(&self) -> bool {
        self.0.scheme() == "http"
    }

    pub fn is_near(&self) -> bool {
        is_loopback(&self.0) || is_private(&self.0)
    }

    pub fn warning(&self) -> Option<&'static str> {
        (self.is_plain() && !is_loopback(&self.0)).then_some(
            "This address uses http://. Passwords and agent tokens would travel unencrypted. Put the hub behind HTTPS, or continue if this is a trial on a network you trust.",
        )
    }

    pub(crate) fn at(&self, path: &str) -> Url {
        let (path, query) = path
            .split_once('?')
            .map_or((path, None), |(a, b)| (a, Some(b)));
        let mut url = self.0.clone();
        url.set_path(path);
        url.set_query(query);
        url
    }
}

impl fmt::Display for Address {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str(&self.0.origin().ascii_serialization())
    }
}
