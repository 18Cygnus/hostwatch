use std::{fmt, time::Duration};

use hw_state::HostPage;
use reqwest::{Client, Error, Url};

#[derive(Clone)]
pub struct Token(String);

impl From<String> for Token {
    fn from(secret: String) -> Self {
        Self(secret)
    }
}

impl fmt::Debug for Token {
    fn fmt(&self, f: &mut fmt::Formatter) -> fmt::Result {
        f.write_str("Token(***)")
    }
}

#[derive(Debug, Clone)]
pub struct Hub {
    client: Client,
    origin: Url,
    token: Token,
}

impl Hub {
    pub fn new(origin: Url, token: Token) -> Result<Self, Error> {
        let client = Client::builder().timeout(Duration::from_secs(10)).build()?;
        Ok(Self {
            client,
            origin,
            token,
        })
    }

    pub async fn hosts(&self) -> Result<HostPage, Error> {
        let mut url = self.origin.clone();
        url.set_path("/api/v1/hosts");
        let request = self.client.get(url).bearer_auth(&self.token.0);
        request.send().await?.error_for_status()?.json().await
    }
}
