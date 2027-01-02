use std::{error::Error, io};

use hw_state::Lost;
use rustls::{CertificateError, InvalidMessage};

use crate::address::Address;

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Fault {
    Timeout,
    Unreachable,
    NotHttps,
    Certificate(Distrust),
    Redirected(Option<Address>),
    NotAHub,
    NeedsSetup,
    WrongPassword,
    Wait { seconds: u64 },
    WrongAddress,
    Said(String),
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Distrust {
    Expired,
    TooEarly,
    OtherName,
    Unknown,
}

impl Distrust {
    fn says(self) -> &'static str {
        match self {
            Self::Expired => "The certificate of this hub has expired. Renew it on the hub.",
            Self::TooEarly => {
                "The certificate of this hub is not valid yet. Check the clock of this computer."
            }
            Self::OtherName => "The certificate at this address belongs to another name.",
            Self::Unknown => {
                "The certificate at this address is not from an authority this computer trusts."
            }
        }
    }
}

impl Fault {
    pub fn says(&self, address: &Address) -> String {
        match self {
            Self::Timeout => "The hub took too long to answer.".into(),
            Self::Unreachable => {
                format!("Could not reach {address}. Check the address and the connection.")
            }
            Self::NotHttps if address.is_near() => format!(
                "{address} does not speak HTTPS. If your hub has none, type http:// before the address."
            ),
            Self::NotHttps => format!("{address} does not speak HTTPS."),
            Self::Certificate(why) => format!("{} Nothing was sent.", why.says()),
            Self::Redirected(Some(other)) => {
                format!("{address} sends you on to {other}. If that is your hub, use that address.")
            }
            Self::Redirected(None) | Self::NotAHub => format!(
                "Something other than hostwatch answers at {address}. If this network has a sign-in page, open it in a browser first."
            ),
            Self::NeedsSetup => {
                format!("This hub is not set up yet. Open {address} in a browser to set it up.")
            }
            Self::WrongPassword => "Email or password is wrong.".into(),
            Self::Wait { .. } => {
                "Too many attempts. A correct password is also refused until the wait ends.".into()
            }
            Self::WrongAddress => format!(
                "{address} is not the public URL of this hub, so the hub refuses sign-in from here. Use its public URL. Is that one wrong? On the hub machine, stop the hub and run: sudo -u hostwatch hw public-url set {address}"
            ),
            Self::Said(words) => words.clone(),
        }
    }
}

impl From<&Fault> for Lost {
    fn from(fault: &Fault) -> Self {
        match fault {
            Fault::Timeout => Self::Timeout,
            Fault::Certificate(_) => Self::Certificate,
            _ => Self::Network,
        }
    }
}

fn of_tls(error: &reqwest::Error) -> Option<&rustls::Error> {
    let mut next: Option<&(dyn Error + 'static)> = Some(error);
    while let Some(one) = next {
        if let Some(found) = one.downcast_ref() {
            return Some(found);
        }
        let wrapped = one.downcast_ref().and_then(io::Error::get_ref);
        next = wrapped.map(|inner| inner as _).or_else(|| one.source());
    }
    None
}

impl From<reqwest::Error> for Fault {
    fn from(error: reqwest::Error) -> Self {
        if error.is_timeout() {
            return Self::Timeout;
        }
        match of_tls(&error) {
            Some(rustls::Error::InvalidCertificate(why)) => Self::Certificate(match why {
                CertificateError::Expired | CertificateError::ExpiredContext { .. } => {
                    Distrust::Expired
                }
                CertificateError::NotValidYet | CertificateError::NotValidYetContext { .. } => {
                    Distrust::TooEarly
                }
                CertificateError::NotValidForName
                | CertificateError::NotValidForNameContext { .. } => Distrust::OtherName,
                _ => Distrust::Unknown,
            }),
            Some(rustls::Error::InvalidMessage(InvalidMessage::InvalidContentType)) => {
                Self::NotHttps
            }
            _ => Self::Unreachable,
        }
    }
}
