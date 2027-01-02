use std::sync::Arc;

use hw_core::{Distrust, Fault};
use rcgen::{BasicConstraints, CertificateParams, IsCa, Issuer, KeyPair, date_time_ymd};
use tokio::{io::AsyncReadExt, net::TcpListener};
use tokio_rustls::{
    TlsAcceptor,
    rustls::{ServerConfig, crypto, pki_types::PrivateKeyDer},
};

use crate::{
    app::App,
    fake::{Fake, PASSWORD},
};

pub struct Authority(Issuer<'static, KeyPair>);

impl Authority {
    pub fn new() -> (Self, String) {
        let key = KeyPair::generate().unwrap();
        let mut params = CertificateParams::new(vec![]).unwrap();
        params.is_ca = IsCa::Ca(BasicConstraints::Unconstrained);
        let pem = params.self_signed(&key).unwrap().pem();
        (Self(Issuer::new(params, key)), pem)
    }

    pub fn acceptor(&self, name: &str, years: [i32; 2]) -> TlsAcceptor {
        let key = KeyPair::generate().unwrap();
        let mut params = CertificateParams::new(vec![name.to_owned()]).unwrap();
        params.not_before = date_time_ymd(years[0], 1, 1);
        params.not_after = date_time_ymd(years[1], 1, 1);
        let certificate = params.signed_by(&key, &self.0).unwrap();
        let provider = Arc::new(crypto::aws_lc_rs::default_provider());
        let config = ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()
            .unwrap()
            .with_no_client_auth()
            .with_single_cert(
                vec![certificate.der().clone()],
                PrivateKeyDer::try_from(key.serialize_der()).unwrap(),
            )
            .unwrap();
        TlsAcceptor::from(Arc::new(config))
    }

    async fn serve(&self, name: &str, years: [i32; 2]) -> String {
        let acceptor = self.acceptor(name, years);
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = format!("127.0.0.1:{}", listener.local_addr().unwrap().port());
        tokio::spawn(async move {
            while let Ok((stream, _)) = listener.accept().await {
                let acceptor = acceptor.clone();
                tokio::spawn(async move {
                    let mut stream = acceptor.accept(stream).await.ok()?;
                    let mut sent = [0; 1];
                    stream.read(&mut sent).await.ok().filter(|n| *n > 0)?;
                    panic!("something was sent over a connection that is not trusted");
                    #[allow(unreachable_code)]
                    Some(())
                });
            }
        });
        address
    }
}

async fn distrust(app: &mut App, address: &str) -> Fault {
    app.sign_in(address, PASSWORD);
    app.fault().await
}

#[tokio::test]
async fn a_certificate_of_an_unknown_authority_stops_the_sign_in() {
    let (authority, _) = Authority::new();
    let address = authority.serve("127.0.0.1", [2020, 2090]).await;
    let fault = distrust(&mut App::new(), &address).await;
    assert_eq!(fault, Fault::Certificate(Distrust::Unknown));
}

#[tokio::test]
async fn a_hub_without_https_is_named_as_such() {
    let fake = Fake::start().await;
    let address = fake.origin.replace("http://", "");
    let fault = distrust(&mut App::new(), &address).await;
    let words = fault.says(&address.parse().unwrap());
    assert!(words.contains("type http://"), "{fault:?} {words}");
    assert_eq!(fault, Fault::NotHttps);
}

#[cfg(target_os = "linux")]
#[tokio::test]
async fn a_trusted_certificate_still_has_to_be_in_time_and_of_this_address() {
    use std::{env, fs, process::Command};

    const TRUST: &str = "HW_TEST_TRUST";

    let name = "tls::a_trusted_certificate_still_has_to_be_in_time_and_of_this_address";
    let Ok(folder) = env::var(TRUST) else {
        let folder = env::temp_dir().join(format!("hw-trust-{}", std::process::id()));
        fs::create_dir_all(&folder).unwrap();
        let status = Command::new(env::current_exe().unwrap())
            .args(["--exact", name, "--nocapture"])
            .env(TRUST, &folder)
            .env("SSL_CERT_FILE", folder.join("ca.pem"))
            .env_remove("SSL_CERT_DIR")
            .status()
            .unwrap();
        fs::remove_dir_all(&folder).unwrap();
        assert!(status.success());
        return;
    };
    let (authority, pem) = Authority::new();
    fs::write(format!("{folder}/ca.pem"), pem).unwrap();
    let mut app = App::new();
    for (name, years, why) in [
        ("127.0.0.1", [2020, 2021], Distrust::Expired),
        ("127.0.0.1", [2080, 2090], Distrust::TooEarly),
        ("hub.example.net", [2020, 2090], Distrust::OtherName),
    ] {
        let address = authority.serve(name, years).await;
        let fault = distrust(&mut app, &address).await;
        assert_eq!(fault, Fault::Certificate(why));
    }
}
