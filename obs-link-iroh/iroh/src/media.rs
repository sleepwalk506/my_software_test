// SPDX-License-Identifier: GPL-2.0-or-later
//! MPEG-TS on loopback, QUIC DATAGRAM across the network. Keep authentication
//! and heartbeat on a separate reliable stream. Never queue stale video.
use super::{Endpoint, Result, Session, event};
use bytes::Bytes;
use iroh::endpoint::Connection;
use std::{
    collections::BTreeMap,
    net::Ipv4Addr,
    time::{Duration, Instant},
};
use tokio::{
    net::UdpSocket,
    time::{MissedTickBehavior, interval},
};

const TS: usize = 188;
const MAX_TS: usize = 7 * TS;
const HEADER: usize = 8;
const REORDER: Duration = Duration::from_millis(32);

fn valid_ts(data: &[u8]) -> bool {
    !data.is_empty()
        && data.len() <= MAX_TS
        && data.len().is_multiple_of(TS)
        && data
            .as_chunks::<TS>()
            .0
            .iter()
            .all(|packet| packet[0] == 0x47)
}

#[derive(Default)]
struct Jitter {
    next: u64,
    pending: BTreeMap<u64, (Instant, Bytes)>,
}
impl Jitter {
    fn push(&mut self, packet: Bytes, now: Instant) {
        if packet.len() <= HEADER || !valid_ts(&packet[HEADER..]) {
            return;
        }
        let seq = u64::from_be_bytes(packet[..HEADER].try_into().unwrap());
        if seq < self.next || seq == u64::MAX {
            return;
        }
        self.pending
            .entry(seq)
            .or_insert_with(|| (now, packet.slice(HEADER..)));
    }
    fn pop(&mut self, now: Instant) -> Option<Bytes> {
        let (&seq, (at, _)) = self.pending.first_key_value()?;
        if seq > self.next && self.pending.len() < 32 && now.duration_since(*at) < REORDER {
            return None;
        }
        self.next = seq + 1;
        Some(self.pending.pop_first()?.1.1)
    }
}

fn path(conn: &Connection) -> &'static str {
    let paths = conn.paths();
    match paths.iter().find(|p| p.is_selected()) {
        Some(p) if p.is_ip() => "DIRECT",
        Some(p) if p.is_relay() => "RELAY",
        _ => "WAIT",
    }
}

fn transmit(conn: &Connection, seq: &mut u64, data: &[u8]) -> Result<()> {
    if !valid_ts(data) {
        return Ok(());
    }
    let Some(max) = conn.max_datagram_size() else {
        return Ok(());
    };
    let capacity = max.saturating_sub(HEADER) / TS * TS;
    if capacity == 0 {
        return Err("media");
    }
    for chunk in data.chunks(capacity) {
        let mut packet = Vec::with_capacity(HEADER + chunk.len());
        packet.extend_from_slice(&seq.to_be_bytes());
        packet.extend_from_slice(chunk);
        *seq += 1;
        match conn.send_datagram(packet.into()) {
            Ok(()) => {}
            // A path change may decrease the MTU between the query and send.
            Err(iroh::endpoint::SendDatagramError::TooLarge) => continue,
            Err(_) => return Err("ended"),
        }
    }
    Ok(())
}

pub async fn forward(ep: &Endpoint, session: &mut Session) -> Result<()> {
    let Session { conn, tx, rx } = session;
    let local = (Ipv4Addr::LOCALHOST, 0);
    let from_obs = UdpSocket::bind(local).await.map_err(|_| "media")?;
    let to_obs = UdpSocket::bind(local).await.map_err(|_| "media")?;
    let reserved = UdpSocket::bind(local).await.map_err(|_| "media")?;
    let dst = reserved.local_addr().map_err(|_| "media")?;
    let src = from_obs.local_addr().map_err(|_| "media")?;
    drop(reserved);
    let mut current = path(conn);
    event(&format!("READY {} {} {current}", src.port(), dst.port()));

    let mut buf = [0u8; 2048];
    let mut seq = 0;
    let mut jitter = Jitter::default();
    let mut heartbeat = [0u8; 8];
    let mut heard = Instant::now();
    let mut down = false;
    let mut pulse = interval(Duration::from_secs(1));
    let mut flush = interval(Duration::from_millis(8));
    pulse.set_missed_tick_behavior(MissedTickBehavior::Skip);
    flush.set_missed_tick_behavior(MissedTickBehavior::Skip);
    loop {
        tokio::select! {
            _ = conn.closed() => return Ok(()),
            incoming = ep.accept() => {
                let Some(other) = incoming else { return Ok(()) };
                other.refuse();
            }
            r = rx.read(&mut heartbeat) => {
                match r {
                    Ok(Some(n)) if n > 0 && heartbeat[..n].iter().all(|&c| c == 1) => {
                        heard = Instant::now();
                    }
                    _ => return Ok(()),
                }
            }
            _ = pulse.tick() => {
                let age = heard.elapsed();
                if age > Duration::from_secs(20) {
                    return Err("lost");
                }
                let failed = age > Duration::from_secs(4);
                if failed != down {
                    down = failed;
                    event(if down { "DOWN" } else { "UP" });
                }
                let route = path(conn);
                if current != route {
                    current = route;
                    event(&format!("PATH {route}"));
                }
                tx.write_all(&[1]).await.map_err(|_| "ended")?;
            }
            r = from_obs.recv_from(&mut buf) => {
                let (size, from) = r.map_err(|_| "media")?;
                if from.ip().is_loopback() && !down {
                    transmit(conn, &mut seq, &buf[..size])?;
                }
            }
            r = conn.read_datagram() => {
                let packet = r.map_err(|_| "ended")?;
                jitter.push(packet, Instant::now());
            }
            _ = flush.tick(), if !jitter.pending.is_empty() => {}
        }
        while let Some(packet) = jitter.pop(Instant::now()) {
            // FFmpeg binds the receiver shortly after READY.
            let _ = to_obs.send_to(&packet, dst).await;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn frame(n: u64) -> Bytes {
        let mut raw = n.to_be_bytes().to_vec();
        raw.extend_from_slice(&[0x47; TS]);
        raw[HEADER + 1] = n as u8;
        raw.into()
    }
    #[test]
    fn loss_reorder_duplicates_and_invalid_frames() {
        let mut j = Jitter::default();
        let now = Instant::now();
        j.push(frame(1), now);
        assert!(j.pop(now).is_none());
        j.push(frame(0), now);
        j.push(frame(0), now);
        assert_eq!(j.pop(now).unwrap()[1], 0);
        assert_eq!(j.pop(now).unwrap()[1], 1);
        j.push(frame(3), now);
        assert!(j.pop(now).is_none());
        assert_eq!(j.pop(now + REORDER).unwrap()[1], 3);
        j.push(frame(2), now);
        j.push(Bytes::from(vec![0; TS + HEADER]), now);
        assert!(j.pending.is_empty());
        assert!(!valid_ts(&[]));
        assert!(!valid_ts(&[0x47; TS - 1]));
        assert!(!valid_ts(&[0x47; TS * 8]));
        assert!(valid_ts(&[0x47; TS * 6]));
    }
}
