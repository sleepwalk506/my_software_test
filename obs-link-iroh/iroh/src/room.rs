// SPDX-License-Identifier: GPL-2.0-or-later
//! A room is one temporary Iroh endpoint. No directory or account is needed.
use data_encoding::{Encoding, Specification};
use iroh::EndpointId;
use std::sync::LazyLock;

use crate::Result;

const VERSION: u8 = 0x30;
pub const TOKEN_LEN: usize = 15;
pub const CODE_LEN: usize = 80;
const ALPHABET: &str = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
static ENCODING: LazyLock<Encoding> = LazyLock::new(|| {
    let mut spec = Specification::new();
    spec.symbols.push_str(ALPHABET);
    spec.encoding().unwrap()
});

// No Debug/Display implementation: this object is a bearer credential.
pub struct Room {
    pub id: EndpointId,
    pub relay: usize,
    pub token: [u8; TOKEN_LEN],
}

impl Room {
    pub fn new(id: EndpointId, relay: usize) -> Result<Self> {
        let mut token = [0; TOKEN_LEN];
        getrandom::fill(&mut token).map_err(|_| "random")?;
        Ok(Self { id, relay, token })
    }

    // 1 version + relay, 32 public key, 15 random admission token, 2 checksum.
    // Only indices into the compiled relay list are accepted. An untrusted
    // code can never specify a URL, IP, executable or command line.
    pub fn code(&self) -> String {
        let mut buf = [0u8; 50];
        buf[0] = VERSION | self.relay as u8;
        buf[1..33].copy_from_slice(self.id.as_bytes());
        buf[33..48].copy_from_slice(&self.token);
        let checksum = (crc32fast::hash(&buf[..48]) as u16).to_be_bytes();
        buf[48..].copy_from_slice(&checksum);
        ENCODING.encode(&buf)
    }

    pub fn parse(s: &str, relay_count: usize) -> Result<Self> {
        if s.len() > 128 {
            return Err("missing");
        }
        let clean: Vec<_> = s
            .bytes()
            .filter(|c| !c.is_ascii_whitespace() && *c != b'-')
            .map(|c| c.to_ascii_uppercase())
            .collect();
        if clean.len() != CODE_LEN {
            return Err("missing");
        }
        let b = ENCODING.decode(&clean).map_err(|_| "missing")?;
        let relay = (b[0] & 15) as usize;
        if b[0] & 0xf0 != VERSION
            || relay >= relay_count
            || b[48..] != (crc32fast::hash(&b[..48]) as u16).to_be_bytes()
        {
            return Err("missing");
        }
        let id = EndpointId::from_bytes(b[1..33].try_into().unwrap()).map_err(|_| "missing")?;
        Ok(Self {
            id,
            relay,
            token: b[33..48].try_into().unwrap(),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn code_roundtrip_and_damage() {
        let id = iroh::SecretKey::from_bytes(&[42; 32]).public();
        let a = Room::new(id, 3).unwrap();
        let b = Room::new(id, 3).unwrap();
        let code = a.code();
        assert_eq!(code.len(), CODE_LEN);
        assert_ne!(code, b.code());
        let printed = format!("{} - {}\n", &code[..40], &code[40..]).to_lowercase();
        let found = Room::parse(&printed, 4).unwrap();
        assert!(found.token == a.token && found.id == id && found.relay == 3);
        assert!(Room::parse(&code, 3).is_err());
        for k in 0..code.len() {
            let mut broken = code.clone().into_bytes();
            broken[k] = if broken[k] == b'A' { b'B' } else { b'A' };
            assert!(Room::parse(std::str::from_utf8(&broken).unwrap(), 4).is_err());
        }
        assert!(Room::parse(&code[..40], 4).is_err());
    }
}
