// SPDX-License-Identifier: GPL-2.0-or-later
//! OBS starts one child per call and keeps its stdin open as a lifetime lease.
#[cfg(all(feature = "local-test", not(debug_assertions)))]
compile_error!("The localhost relay fixture is for debug tests only.");

mod media;
mod room;

use iroh::{
    Endpoint, EndpointAddr, RelayMode, RelayUrl, Watcher,
    endpoint::{Connection, Incoming, QuicTransportConfig, RecvStream, SendStream, presets},
};
use room::{Room, TOKEN_LEN};
use std::{
    io::{self, BufRead, Write},
    time::Duration,
};
use subtle::ConstantTimeEq;
use tokio::time::timeout;

type Result<T> = std::result::Result<T, &'static str>;
const ALPN: &[u8] = b"obs-link/iroh/3";
const ROOM_TTL: Duration = Duration::from_secs(300);
const ACK: &[u8; 4] = b"OK03";

fn event(line: &str) {
    let mut w = io::stdout().lock();
    let _ = writeln!(w, "{line}");
    let _ = w.flush();
}

struct Session {
    conn: Connection,
    tx: SendStream,
    rx: RecvStream,
}

// Keep this order stable across compatible releases. The code carries an
// index of the actual home relay. No public DNS/Pkarr identity publication.
#[cfg(not(feature = "local-test"))]
fn relays() -> Result<Vec<RelayUrl>> {
    use iroh::defaults::prod::*;
    Ok(vec![
        default_ap_relay().url,
        default_eu_relay().url,
        default_na_east_relay().url,
        default_na_west_relay().url,
    ])
}

#[cfg(feature = "local-test")]
fn relays() -> Result<Vec<RelayUrl>> {
    let port = std::env::var("OBS_LINK_TEST_PORT")
        .map_err(|_| "test")?
        .parse::<u16>()
        .map_err(|_| "test")?;
    Ok(vec![
        format!("https://127.0.0.1:{port}")
            .parse()
            .map_err(|_| "test")?,
    ])
}

async fn endpoint(urls: &[RelayUrl], host: bool) -> Result<Endpoint> {
    let transport = QuicTransportConfig::builder()
        .max_concurrent_bidi_streams(1u32.into())
        .max_concurrent_uni_streams(0u32.into())
        .datagram_send_buffer_size(96 * 1024)
        .datagram_receive_buffer_size(Some(128 * 1024))
        .build();
    let mut builder = Endpoint::builder(presets::Minimal)
        .relay_mode(RelayMode::custom(urls.iter().cloned()))
        .transport_config(transport);
    if host {
        builder = builder.alpns(vec![ALPN.to_vec()]);
    }
    #[cfg(not(feature = "local-test"))]
    let builder = builder.proxy_from_env();
    #[cfg(feature = "local-test")]
    let builder = {
        // Only the isolated loopback fixture has a self-signed HTTPS cert.
        let b = builder
            .clear_ip_transports()
            .ca_tls_config(iroh::tls::CaTlsConfig::insecure_skip_verify());
        if std::env::var_os("OBS_LINK_TEST_RELAY_ONLY").is_some() {
            b
        } else {
            b.bind_addr("127.0.0.1:0").map_err(|_| "test")?
        }
    };
    builder.bind().await.map_err(|_| "network")
}

async fn admit(incoming: Incoming, room: &Room) -> Result<Session> {
    let conn = incoming.await.map_err(|_| "network")?;
    let (mut tx, mut rx) = conn.accept_bi().await.map_err(|_| "network")?;
    let mut presented = [0; TOKEN_LEN];
    rx.read_exact(&mut presented).await.map_err(|_| "missing")?;
    if !bool::from(room.token.ct_eq(&presented)) {
        conn.close(1u32.into(), b"denied");
        return Err("missing");
    }
    tx.write_all(ACK).await.map_err(|_| "network")?;
    Ok(Session { conn, tx, rx })
}

async fn host(ep: &Endpoint, urls: &[RelayUrl]) -> Result<Session> {
    // Don't show a room until the relay confirms it can route to this endpoint.
    timeout(Duration::from_secs(19), ep.online())
        .await
        .map_err(|_| "relay")?;
    let relay = ep
        .home_relay_status()
        .get()
        .iter()
        .filter(|status| status.is_connected())
        .find_map(|status| urls.iter().position(|url| url == status.url()))
        .ok_or("relay")?;
    let room = Room::new(ep.id(), relay)?;
    event(&format!("CODE {}", room.code()));
    let ttl = ROOM_TTL;
    #[cfg(feature = "local-test")]
    let ttl = if std::env::var_os("OBS_LINK_TEST_SHORT_TTL").is_some() {
        Duration::from_secs(1)
    } else {
        ttl
    };
    timeout(ttl, async {
        loop {
            let incoming = ep.accept().await.ok_or("network")?;
            // A failed handshake cannot consume the room or extend the deadline.
            if let Ok(Ok(session)) = timeout(Duration::from_secs(5), admit(incoming, &room)).await {
                ep.set_alpns(Vec::new());
                return Ok(session);
            }
        }
    })
    .await
    .map_err(|_| "expired")?
}

async fn join(ep: &Endpoint, room: Room, urls: &[RelayUrl]) -> Result<Session> {
    let addr = EndpointAddr::new(room.id).with_relay_url(urls[room.relay].clone());
    let conn = ep.connect(addr, ALPN).await.map_err(|_| "unavailable")?;
    let (mut tx, mut rx) = conn.open_bi().await.map_err(|_| "unavailable")?;
    tx.write_all(&room.token).await.map_err(|_| "unavailable")?;
    let mut reply = [0u8; 4];
    rx.read_exact(&mut reply).await.map_err(|_| "unavailable")?;
    if &reply != ACK {
        return Err("missing");
    }
    Ok(Session { conn, tx, rx })
}

async fn run(cmd: &str, mut stop: tokio::sync::oneshot::Receiver<()>) -> Result<()> {
    let urls = relays()?;
    let room = if cmd == "CREATE" {
        None
    } else {
        Some(Room::parse(
            cmd.strip_prefix("JOIN ").ok_or("missing")?,
            urls.len(),
        )?)
    };
    let ep = timeout(Duration::from_secs(5), endpoint(&urls, room.is_none()))
        .await
        .map_err(|_| "network")??;
    let pairing = async {
        match room {
            None => host(&ep, &urls).await,
            Some(code) => timeout(Duration::from_secs(24), join(&ep, code, &urls))
                .await
                .map_err(|_| "unavailable")?,
        }
    };
    let mut session = tokio::select! {
        _ = &mut stop => return Ok(()),
        result = pairing => result?,
    };
    event("MATCH");
    let result = tokio::select! {
        _ = stop => Ok(()),
        result = media::forward(&ep, &mut session) => result,
    };
    session.conn.close(0u32.into(), b"ended");
    let _ = timeout(Duration::from_millis(350), ep.close()).await;
    result
}

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn main() {
    #[cfg(feature = "local-test")]
    if std::env::args().nth(1).as_deref() == Some("--test-relay") {
        let (_, url, _server) = iroh::test_utils::run_relay_server_with(false)
            .await
            .unwrap();
        event(&format!("PORT {}", url.port().unwrap()));
        std::future::pending::<()>().await;
        return;
    }
    let mut input = io::stdin().lock().lines();
    let Some(Ok(cmd)) = input.next() else { return };
    drop(input);
    let (stop_tx, stop_rx) = tokio::sync::oneshot::channel();
    std::thread::spawn(move || {
        let mut line = String::new();
        let _ = io::stdin().read_line(&mut line);
        let _ = stop_tx.send(());
    });
    let reason = run(cmd.trim(), stop_rx).await.err().unwrap_or("ended");
    event(&format!("END {reason}"));
}
