//! Standalone `fc-file-sig/v1` file signature verifier (classical `EdDSA` / `RS256` and opt-in
//! post-quantum hybrid `ML-DSA-65`, FIPS 204).

use base64::Engine as _;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use ed25519_dalek::{Signature as EdSignature, VerifyingKey as EdVerifyingKey};
use jsonwebtoken::{Algorithm, DecodingKey};
use ml_dsa::signature::Verifier as _;
use ml_dsa::{
    EncodedSignature as MlEncodedSig, EncodedVerifyingKey as MlEncodedKey, MlDsa65,
    Signature as MlSignature, VerifyingKey as MlVerifyingKey,
};
use serde::Deserialize;
use sha2::{Digest, Sha256, Sha512};
use std::collections::{HashMap, HashSet};
use std::io::Read;

pub const VERSION: &str = "fc-file-sig/v1";
pub const ZIP_MANIFEST_PATH: &str = "META-INF/signature.fcsig.json";
pub const MAX_ENVELOPE_BYTES: usize = 256 * 1024;
pub const MAX_SIGNATURES: usize = 16;

const DOMAIN_PREFIX: &[u8] = b"fc-file-sig/v1\x00";
const ML_DSA_65_PUB_BYTES: usize = 1952;
const ML_DSA_65_SIG_BYTES: usize = 3309;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub enum Policy {
    #[default]
    Classical,
    Hybrid,
    Pq,
}

impl Policy {
    pub fn parse(s: &str) -> Result<Self, FileSignError> {
        match s.trim().to_ascii_lowercase().as_str() {
            "" | "classical" => Ok(Self::Classical),
            "hybrid" => Ok(Self::Hybrid),
            "pq" => Ok(Self::Pq),
            other => Err(FileSignError::new(
                "malformed",
                format!("unknown policy {other:?}"),
            )),
        }
    }
}

#[derive(Debug, thiserror::Error)]
#[error("filesign: {reason}: {detail}")]
pub struct FileSignError {
    pub reason: &'static str,
    pub detail: String,
}

impl FileSignError {
    fn new(reason: &'static str, detail: impl Into<String>) -> Self {
        Self {
            reason,
            detail: detail.into(),
        }
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct FileDigest {
    pub path: String,
    pub sha256: String,
    pub sha512: String,
    #[serde(rename = "sizeBytes")]
    pub size_bytes: i64,
    #[serde(rename = "contentType", default)]
    pub content_type: Option<String>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct FileSignPayload {
    pub version: String,
    pub issuer: String,
    #[serde(rename = "issuedAt")]
    pub issued_at: String,
    #[serde(rename = "clientId", default)]
    pub client_id: Option<String>,
    #[serde(default)]
    pub purpose: Option<String>,
    pub files: Vec<FileDigest>,
    #[serde(default)]
    pub metadata: HashMap<String, String>,
}

#[derive(Debug, Clone)]
pub struct VerifiedSignature {
    pub alg: String,
    pub kid: String,
}

#[derive(Debug, Clone)]
pub struct VerifiedManifest {
    pub payload: FileSignPayload,
    pub signatures: Vec<VerifiedSignature>,
    pub hybrid: bool,
}

#[derive(Debug, Clone, Default)]
pub struct VerifyOptions {
    pub policy: Policy,
    pub expected_issuer: Option<String>,
    pub expected_client_id: Option<String>,
    pub expected_purpose: Option<String>,
    pub strict_all_signatures: bool,
}

#[derive(Clone)]
enum KeyMaterial {
    Ed25519(EdVerifyingKey),
    Rsa(Box<DecodingKey>),
    MlDsa65(Box<MlVerifyingKey<MlDsa65>>),
}

#[derive(Clone)]
struct PublicKeyEntry {
    alg: &'static str,
    material: KeyMaterial,
}

#[derive(Clone, Default)]
pub struct KeySet {
    keys: HashMap<String, PublicKeyEntry>,
}

impl std::fmt::Debug for KeySet {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("KeySet")
            .field("key_count", &self.keys.len())
            .finish()
    }
}

#[derive(Deserialize)]
struct JwksDoc {
    keys: Vec<serde_json::Value>,
}

#[derive(Deserialize)]
struct EnvelopeDoc {
    version: String,
    #[serde(rename = "payloadCanonical")]
    payload_canonical: String,
    signatures: Vec<SigEntryDoc>,
}

#[derive(Deserialize)]
struct SigEntryDoc {
    alg: String,
    kid: String,
    sig: String,
}

impl KeySet {
    pub fn parse_jwks(jwks_json: &[u8]) -> Result<Self, FileSignError> {
        let doc: JwksDoc = serde_json::from_slice(jwks_json)
            .map_err(|e| FileSignError::new("malformed", format!("invalid JWKS JSON: {e}")))?;
        let mut keys = HashMap::new();
        for raw in doc.keys {
            let Some(obj) = raw.as_object() else { continue };
            let kid = obj.get("kid").and_then(|v| v.as_str()).unwrap_or("");
            if !is_valid_kid(kid) {
                continue;
            }
            let use_str = obj.get("use").and_then(|v| v.as_str()).unwrap_or("sig");
            if !use_str.is_empty() && use_str != "sig" {
                continue;
            }
            let kty = obj.get("kty").and_then(|v| v.as_str()).unwrap_or("");
            match kty {
                "OKP" => {
                    let crv = obj.get("crv").and_then(|v| v.as_str()).unwrap_or("");
                    let alg = obj.get("alg").and_then(|v| v.as_str()).unwrap_or("EdDSA");
                    if crv != "Ed25519" || (!alg.is_empty() && alg != "EdDSA") {
                        continue;
                    }
                    if obj.contains_key("d") {
                        return Err(FileSignError::new(
                            "malformed",
                            "JWK carries private member d",
                        ));
                    }
                    let x = decode_b64url(obj.get("x").and_then(|v| v.as_str()).unwrap_or(""))?;
                    let arr: [u8; 32] = x.try_into().map_err(|_| {
                        FileSignError::new("malformed", "invalid Ed25519 key length")
                    })?;
                    let vk = EdVerifyingKey::from_bytes(&arr).map_err(|e| {
                        FileSignError::new("malformed", format!("bad Ed25519 key: {e}"))
                    })?;
                    if keys.contains_key(kid) {
                        return Err(FileSignError::new(
                            "malformed",
                            format!("duplicate kid {kid}"),
                        ));
                    }
                    keys.insert(
                        kid.to_string(),
                        PublicKeyEntry {
                            alg: "EdDSA",
                            material: KeyMaterial::Ed25519(vk),
                        },
                    );
                }
                "RSA" => {
                    let alg = obj.get("alg").and_then(|v| v.as_str()).unwrap_or("RS256");
                    if !alg.is_empty() && alg != "RS256" {
                        continue;
                    }
                    if obj.contains_key("d") {
                        return Err(FileSignError::new(
                            "malformed",
                            "JWK carries private member d",
                        ));
                    }
                    let n = obj.get("n").and_then(|v| v.as_str()).unwrap_or("");
                    let e = obj.get("e").and_then(|v| v.as_str()).unwrap_or("");
                    let nb = decode_b64url(n)?;
                    let eb = decode_b64url(e)?;
                    let n_trimmed = strip_leading_zeros(&nb);
                    let Some(&n_first) = n_trimmed.first() else {
                        return Err(FileSignError::new("malformed", "RSA modulus < 2048 bits"));
                    };
                    let bit_len =
                        (n_trimmed.len() - 1) * 8 + (8 - n_first.leading_zeros() as usize);
                    if bit_len < 2048 {
                        return Err(FileSignError::new("malformed", "RSA modulus < 2048 bits"));
                    }
                    let e_trimmed = strip_leading_zeros(&eb);
                    let Some(&e_last) = e_trimmed.last() else {
                        return Err(FileSignError::new("malformed", "invalid RSA exponent"));
                    };
                    if (e_last & 1) == 0 || (e_trimmed.len() == 1 && e_last < 3) {
                        return Err(FileSignError::new("malformed", "invalid RSA exponent"));
                    }
                    let dk = DecodingKey::from_rsa_components(n, e).map_err(|err| {
                        FileSignError::new("malformed", format!("invalid RSA key: {err}"))
                    })?;
                    if keys.contains_key(kid) {
                        return Err(FileSignError::new(
                            "malformed",
                            format!("duplicate kid {kid}"),
                        ));
                    }
                    keys.insert(
                        kid.to_string(),
                        PublicKeyEntry {
                            alg: "RS256",
                            material: KeyMaterial::Rsa(Box::new(dk)),
                        },
                    );
                }
                "AKP" => {
                    let alg = obj.get("alg").and_then(|v| v.as_str()).unwrap_or("");
                    if alg != "ML-DSA-65" {
                        continue;
                    }
                    if obj.contains_key("priv") {
                        return Err(FileSignError::new("malformed", "AKP JWK carries priv"));
                    }
                    let pub_bytes =
                        decode_b64url(obj.get("pub").and_then(|v| v.as_str()).unwrap_or(""))?;
                    if pub_bytes.len() != ML_DSA_65_PUB_BYTES {
                        return Err(FileSignError::new(
                            "malformed",
                            "invalid ML-DSA-65 pub length",
                        ));
                    }
                    let enc = MlEncodedKey::<MlDsa65>::try_from(pub_bytes.as_slice())
                        .map_err(|_| FileSignError::new("malformed", "invalid ML-DSA-65 pub"))?;
                    let vk = MlVerifyingKey::<MlDsa65>::decode(&enc);
                    if keys.contains_key(kid) {
                        return Err(FileSignError::new(
                            "malformed",
                            format!("duplicate kid {kid}"),
                        ));
                    }
                    keys.insert(
                        kid.to_string(),
                        PublicKeyEntry {
                            alg: "ML-DSA-65",
                            material: KeyMaterial::MlDsa65(Box::new(vk)),
                        },
                    );
                }
                _ => {}
            }
        }
        Ok(Self { keys })
    }

    pub fn verify_envelope(
        &self,
        envelope_bytes: &[u8],
        opts: &VerifyOptions,
    ) -> Result<VerifiedManifest, FileSignError> {
        if envelope_bytes.is_empty() {
            return Err(FileSignError::new("malformed", "empty envelope"));
        }
        if envelope_bytes.len() > MAX_ENVELOPE_BYTES {
            return Err(FileSignError::new(
                "envelope_too_large",
                "envelope exceeds limit",
            ));
        }
        let env: EnvelopeDoc = serde_json::from_slice(envelope_bytes)
            .map_err(|e| FileSignError::new("malformed", format!("invalid envelope JSON: {e}")))?;
        if env.version != VERSION {
            return Err(FileSignError::new(
                "unsupported_version",
                format!("version {}", env.version),
            ));
        }
        if env.payload_canonical.is_empty() || env.signatures.is_empty() {
            return Err(FileSignError::new(
                "malformed",
                "missing payloadCanonical or signatures",
            ));
        }
        if env.signatures.len() > MAX_SIGNATURES {
            return Err(FileSignError::new(
                "malformed",
                format!(
                    "too many signatures ({} > {MAX_SIGNATURES})",
                    env.signatures.len()
                ),
            ));
        }
        let payload_bytes = decode_b64url(&env.payload_canonical)?;
        let mut signing_input = Vec::with_capacity(DOMAIN_PREFIX.len() + payload_bytes.len());
        signing_input.extend_from_slice(DOMAIN_PREFIX);
        signing_input.extend_from_slice(&payload_bytes);

        let mut verified = Vec::new();
        let mut seen_kids = HashSet::new();
        let mut has_classical = false;
        let mut has_pq = false;

        for entry in &env.signatures {
            if !matches!(entry.alg.as_str(), "EdDSA" | "RS256" | "ML-DSA-65") {
                return Err(FileSignError::new(
                    "unsupported_alg",
                    format!("unsupported alg {}", entry.alg),
                ));
            }
            if !is_valid_kid(&entry.kid) {
                return Err(FileSignError::new(
                    "malformed",
                    format!("invalid kid {}", entry.kid),
                ));
            }
            if !seen_kids.insert(entry.kid.as_str()) {
                return Err(FileSignError::new(
                    "malformed",
                    format!("duplicate signature kid {}", entry.kid),
                ));
            }
            let sig_bytes = decode_b64url(&entry.sig)?;
            if entry.alg == "ML-DSA-65" && sig_bytes.len() != ML_DSA_65_SIG_BYTES {
                return Err(FileSignError::new(
                    "invalid_signature",
                    "invalid ML-DSA-65 signature length",
                ));
            }
            let Some(pub_key) = self.keys.get(&entry.kid) else {
                if opts.strict_all_signatures {
                    return Err(FileSignError::new(
                        "unknown_key",
                        format!("unknown kid {}", entry.kid),
                    ));
                }
                continue;
            };
            if pub_key.alg != entry.alg {
                return Err(FileSignError::new(
                    "key_alg_mismatch",
                    format!(
                        "kid {} has alg {}, sig claims {}",
                        entry.kid, pub_key.alg, entry.alg
                    ),
                ));
            }
            if !verify_material(&pub_key.material, &signing_input, &entry.sig, &sig_bytes) {
                return Err(FileSignError::new(
                    "invalid_signature",
                    format!("signature failed for {}/{}", entry.alg, entry.kid),
                ));
            }
            verified.push(VerifiedSignature {
                alg: entry.alg.clone(),
                kid: entry.kid.clone(),
            });
            if matches!(entry.alg.as_str(), "EdDSA" | "RS256") {
                has_classical = true;
            }
            if entry.alg == "ML-DSA-65" {
                has_pq = true;
            }
        }

        if verified.is_empty() {
            return Err(FileSignError::new(
                "unknown_key",
                "no signature matched a trusted key",
            ));
        }
        match opts.policy {
            Policy::Classical if !has_classical => {
                return Err(FileSignError::new(
                    "policy_not_met",
                    "classical policy requires EdDSA or RS256",
                ));
            }
            Policy::Hybrid if !has_classical || !has_pq => {
                return Err(FileSignError::new(
                    "policy_not_met",
                    "hybrid policy requires classical + ML-DSA-65",
                ));
            }
            Policy::Pq if !has_pq => {
                return Err(FileSignError::new(
                    "policy_not_met",
                    "pq policy requires ML-DSA-65",
                ));
            }
            _ => {}
        }

        let payload: FileSignPayload = serde_json::from_slice(&payload_bytes)
            .map_err(|e| FileSignError::new("malformed", format!("invalid payload JSON: {e}")))?;
        if payload.version != VERSION {
            return Err(FileSignError::new(
                "unsupported_version",
                "payload version mismatch",
            ));
        }
        if payload.issuer.is_empty()
            || !is_valid_rfc3339(&payload.issued_at)
            || payload.files.is_empty()
        {
            return Err(FileSignError::new(
                "malformed",
                "payload missing or invalid required fields",
            ));
        }
        let mut seen = HashSet::new();
        for f in &payload.files {
            validate_path(&f.path)?;
            if !seen.insert(f.path.as_str()) {
                return Err(FileSignError::new(
                    "malformed",
                    format!("duplicate path {}", f.path),
                ));
            }
            if f.size_bytes < 0 {
                return Err(FileSignError::new("malformed", "negative sizeBytes"));
            }
            if decode_b64url(&f.sha256)?.len() != 32 || decode_b64url(&f.sha512)?.len() != 64 {
                return Err(FileSignError::new("malformed", "invalid digest length"));
            }
        }
        if let Some(want) = &opts.expected_issuer
            && &payload.issuer != want
        {
            return Err(FileSignError::new("issuer_mismatch", "issuer mismatch"));
        }
        if let Some(want) = &opts.expected_client_id
            && payload.client_id.as_deref() != Some(want.as_str())
        {
            return Err(FileSignError::new("client_mismatch", "clientId mismatch"));
        }
        if let Some(want) = &opts.expected_purpose
            && payload.purpose.as_deref() != Some(want.as_str())
        {
            return Err(FileSignError::new("purpose_mismatch", "purpose mismatch"));
        }

        Ok(VerifiedManifest {
            payload,
            signatures: verified,
            hybrid: has_classical && has_pq,
        })
    }

    pub fn verify_files<F, R>(
        &self,
        envelope_bytes: &[u8],
        mut open: F,
        opts: &VerifyOptions,
    ) -> Result<VerifiedManifest, FileSignError>
    where
        F: FnMut(&str) -> Result<R, String>,
        R: Read,
    {
        let vm = self.verify_envelope(envelope_bytes, opts)?;
        for fd in &vm.payload.files {
            let mut reader = open(&fd.path)
                .map_err(|e| FileSignError::new("file_missing", format!("{}: {e}", fd.path)))?;
            verify_reader_against_digest(&mut reader, fd)?;
        }
        Ok(vm)
    }
}

fn verify_reader_against_digest<R: Read>(
    r: &mut R,
    want: &FileDigest,
) -> Result<(), FileSignError> {
    let mut h256 = Sha256::new();
    let mut h512 = Sha512::new();
    let mut buf = [0u8; 32 * 1024];
    let mut total: i64 = 0;
    loop {
        let n = r
            .read(&mut buf)
            .map_err(|e| FileSignError::new("malformed", format!("read failed: {e}")))?;
        if n == 0 {
            break;
        }
        h256.update(&buf[..n]);
        h512.update(&buf[..n]);
        total += n as i64;
    }
    if total != want.size_bytes {
        return Err(FileSignError::new(
            "size_mismatch",
            format!("{}: size mismatch", want.path),
        ));
    }
    let want256 = decode_b64url(&want.sha256)?;
    let want512 = decode_b64url(&want.sha512)?;
    let got256 = h256.finalize();
    let got512 = h512.finalize();
    if !ct_eq(&got256[..], &want256) || !ct_eq(&got512[..], &want512) {
        return Err(FileSignError::new(
            "digest_mismatch",
            format!("{}: digest mismatch", want.path),
        ));
    }
    Ok(())
}

fn ct_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0u8;
    for (&x, &y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    std::hint::black_box(diff) == 0
}

fn strip_leading_zeros(b: &[u8]) -> &[u8] {
    let first_nonzero = b.iter().position(|&x| x != 0).unwrap_or(b.len());
    &b[first_nonzero..]
}

fn verify_material(mat: &KeyMaterial, msg: &[u8], sig_b64: &str, sig_bytes: &[u8]) -> bool {
    match mat {
        KeyMaterial::Ed25519(vk) => {
            let Ok(sig) = EdSignature::from_slice(sig_bytes) else {
                return false;
            };
            vk.verify_strict(msg, &sig).is_ok()
        }
        KeyMaterial::Rsa(dk) => {
            jsonwebtoken::crypto::verify(sig_b64, msg, dk, Algorithm::RS256).unwrap_or(false)
        }
        KeyMaterial::MlDsa65(vk) => {
            let Ok(enc) = MlEncodedSig::<MlDsa65>::try_from(sig_bytes) else {
                return false;
            };
            let Some(sig) = MlSignature::<MlDsa65>::decode(&enc) else {
                return false;
            };
            vk.verify(msg, &sig).is_ok()
        }
    }
}

fn parse_ascii_digits(bytes: &[u8]) -> Option<u32> {
    if bytes.is_empty() {
        return None;
    }
    let mut val = 0u32;
    for &b in bytes {
        if !b.is_ascii_digit() {
            return None;
        }
        val = val.checked_mul(10)?.checked_add(u32::from(b - b'0'))?;
    }
    Some(val)
}

fn is_valid_rfc3339(s: &str) -> bool {
    let bytes = s.as_bytes();
    if bytes.len() < 20 {
        return false;
    }
    let Some(year) = parse_ascii_digits(&bytes[0..4]) else {
        return false;
    };
    if bytes[4] != b'-' {
        return false;
    }
    let Some(month) = parse_ascii_digits(&bytes[5..7]) else {
        return false;
    };
    if bytes[7] != b'-' {
        return false;
    }
    let Some(day) = parse_ascii_digits(&bytes[8..10]) else {
        return false;
    };
    if !matches!(bytes[10], b'T' | b't') {
        return false;
    }
    let Some(hour) = parse_ascii_digits(&bytes[11..13]) else {
        return false;
    };
    if bytes[13] != b':' {
        return false;
    }
    let Some(minute) = parse_ascii_digits(&bytes[14..16]) else {
        return false;
    };
    if bytes[16] != b':' {
        return false;
    }
    let Some(second) = parse_ascii_digits(&bytes[17..19]) else {
        return false;
    };

    let is_leap = (year.is_multiple_of(4) && !year.is_multiple_of(100)) || year.is_multiple_of(400);
    let max_day = match month {
        1 | 3 | 5 | 7 | 8 | 10 | 12 => 31,
        4 | 6 | 9 | 11 => 30,
        2 => {
            if is_leap {
                29
            } else {
                28
            }
        }
        _ => return false,
    };
    if day < 1 || day > max_day || hour > 23 || minute > 59 || second > 59 {
        return false;
    }

    let mut rest = &bytes[19..];
    if let Some(after_dot) = rest.strip_prefix(b".") {
        let frac_len = after_dot.iter().take_while(|b| b.is_ascii_digit()).count();
        if frac_len == 0 {
            return false;
        }
        rest = &after_dot[frac_len..];
    }

    match rest {
        [b'Z' | b'z'] => true,
        [b'+' | b'-', h1, h2, b':', m1, m2] => {
            let Some(off_hour) = parse_ascii_digits(&[*h1, *h2]) else {
                return false;
            };
            let Some(off_min) = parse_ascii_digits(&[*m1, *m2]) else {
                return false;
            };
            off_hour <= 23 && off_min <= 59
        }
        _ => false,
    }
}

pub fn validate_path(p: &str) -> Result<(), FileSignError> {
    if p.is_empty() || p.len() > 512 || p == ZIP_MANIFEST_PATH {
        return Err(FileSignError::new("invalid_path", "invalid path"));
    }
    if p.starts_with('/') || p.ends_with('/') || p.contains('\\') {
        return Err(FileSignError::new("invalid_path", "unsafe path"));
    }
    for seg in p.split('/') {
        if seg.is_empty()
            || seg == "."
            || seg == ".."
            || !seg
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
        {
            return Err(FileSignError::new(
                "invalid_path",
                "disallowed path segment",
            ));
        }
    }
    Ok(())
}

fn is_valid_kid(kid: &str) -> bool {
    !kid.is_empty()
        && kid.len() <= 64
        && kid
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
}

fn decode_b64url(s: &str) -> Result<Vec<u8>, FileSignError> {
    if s.is_empty()
        || !s
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    {
        return Err(FileSignError::new("malformed", "non-canonical base64url"));
    }
    let decoded = URL_SAFE_NO_PAD
        .decode(s)
        .map_err(|_| FileSignError::new("malformed", "invalid base64url"))?;
    if URL_SAFE_NO_PAD.encode(&decoded) != s {
        return Err(FileSignError::new(
            "malformed",
            "non-canonical base64url trailing bits",
        ));
    }
    Ok(decoded)
}

#[cfg(test)]
mod tests {
    use super::*;
    use base64::engine::general_purpose::STANDARD;
    use std::io::Cursor;

    #[derive(Deserialize)]
    struct VectorDoc {
        jwks: serde_json::Value,
        cases: Vec<VectorCase>,
    }

    #[derive(Deserialize)]
    struct VectorCase {
        name: String,
        policy: String,
        #[serde(rename = "expectedIssuer")]
        expected_issuer: Option<String>,
        #[serde(rename = "expectedClientId")]
        expected_client_id: Option<String>,
        #[serde(rename = "expectedPurpose")]
        expected_purpose: Option<String>,
        envelope: serde_json::Value,
        files: HashMap<String, String>,
        expect: String,
        #[serde(rename = "expectHybrid", default)]
        expect_hybrid: bool,
    }

    #[test]
    fn fcsig_v1_conformance_vectors() {
        let raw = include_str!("../tests/fixtures/filesign/fcsig-v1.json");
        let doc: VectorDoc = serde_json::from_str(raw).expect("parse vector");
        let jwks_bytes = serde_json::to_vec(&doc.jwks).expect("jwks bytes");
        let ks = KeySet::parse_jwks(&jwks_bytes).expect("parse jwks");

        for c in doc.cases {
            let env_bytes = serde_json::to_vec(&c.envelope).expect("env bytes");
            let decoded: HashMap<String, Vec<u8>> = c
                .files
                .iter()
                .map(|(k, v)| (k.clone(), STANDARD.decode(v).expect("b64 file")))
                .collect();
            let opts = VerifyOptions {
                policy: Policy::parse(&c.policy).expect("policy"),
                expected_issuer: c.expected_issuer,
                expected_client_id: c.expected_client_id,
                expected_purpose: c.expected_purpose,
                strict_all_signatures: false,
            };
            match ks.verify_files(
                &env_bytes,
                |p| {
                    decoded
                        .get(p)
                        .cloned()
                        .map(Cursor::new)
                        .ok_or_else(|| format!("missing {p}"))
                },
                &opts,
            ) {
                Ok(vm) => {
                    assert_eq!("valid", c.expect, "case {}", c.name);
                    assert_eq!(c.expect_hybrid, vm.hybrid, "case {} hybrid", c.name);
                }
                Err(e) => {
                    assert_eq!(e.reason, c.expect, "case {} ({e})", c.name);
                }
            }
        }
    }

    fn make_signed_ed25519_case(issued_at: &str) -> (KeySet, serde_json::Value) {
        use ed25519_dalek::{Signer as _, SigningKey};

        let sk = SigningKey::from_bytes(&[7u8; 32]);
        let vk = sk.verifying_key();
        let kid = "rust-ed-1";
        let jwks = serde_json::json!({
            "keys": [{
                "kty": "OKP",
                "crv": "Ed25519",
                "alg": "EdDSA",
                "kid": kid,
                "x": URL_SAFE_NO_PAD.encode(vk.to_bytes()),
            }]
        });
        let jwks_bytes = serde_json::to_vec(&jwks).expect("jwks bytes");
        let ks = KeySet::parse_jwks(&jwks_bytes).expect("parse jwks");

        let content = b"hello rust filesign";
        let payload = serde_json::json!({
            "version": VERSION,
            "issuer": "https://rust-test.example",
            "issuedAt": issued_at,
            "files": [{
                "path": "a.txt",
                "sha256": URL_SAFE_NO_PAD.encode(Sha256::digest(content)),
                "sha512": URL_SAFE_NO_PAD.encode(Sha512::digest(content)),
                "sizeBytes": content.len(),
            }]
        });
        let payload_bytes = serde_json::to_vec(&payload).expect("payload bytes");
        let mut signing_input = Vec::with_capacity(DOMAIN_PREFIX.len() + payload_bytes.len());
        signing_input.extend_from_slice(DOMAIN_PREFIX);
        signing_input.extend_from_slice(&payload_bytes);
        let sig = sk.sign(&signing_input);

        let env = serde_json::json!({
            "version": VERSION,
            "payloadCanonical": URL_SAFE_NO_PAD.encode(&payload_bytes),
            "signatures": [{
                "alg": "EdDSA",
                "kid": kid,
                "sig": URL_SAFE_NO_PAD.encode(sig.to_bytes()),
            }]
        });
        (ks, env)
    }

    #[test]
    fn rejects_leading_zero_padded_weak_rsa_modulus_and_bad_exponent() {
        // 256 raw bytes, but first 128 bytes are 0x00 -> only 1024 significant bits.
        let mut padded_weak = vec![0u8; 128];
        padded_weak.push(0x80);
        padded_weak.extend(std::iter::repeat_n(0x01u8, 127));
        assert_eq!(padded_weak.len(), 256);

        let jwks_padded = serde_json::json!({
            "keys": [{
                "kty": "RSA",
                "alg": "RS256",
                "kid": "rsa-padded",
                "n": URL_SAFE_NO_PAD.encode(&padded_weak),
                "e": URL_SAFE_NO_PAD.encode([0x01u8, 0x00, 0x01]),
            }]
        });
        let err = KeySet::parse_jwks(&serde_json::to_vec(&jwks_padded).expect("json"))
            .expect_err("padded weak RSA modulus must be rejected");
        assert_eq!(err.reason, "malformed");

        // 256 bytes starting with 0x7f -> 2047 bits -> rejected.
        let mut bits_2047 = vec![0x7fu8];
        bits_2047.extend(std::iter::repeat_n(0xffu8, 255));
        let jwks_2047 = serde_json::json!({
            "keys": [{
                "kty": "RSA",
                "alg": "RS256",
                "kid": "rsa-2047",
                "n": URL_SAFE_NO_PAD.encode(&bits_2047),
                "e": URL_SAFE_NO_PAD.encode([0x01u8, 0x00, 0x01]),
            }]
        });
        let err = KeySet::parse_jwks(&serde_json::to_vec(&jwks_2047).expect("json"))
            .expect_err("2047-bit RSA modulus must be rejected");
        assert_eq!(err.reason, "malformed");

        // Valid 2048-bit modulus with bad exponents (e=1, e=2, even e) -> rejected.
        let mut valid_n = vec![0x80u8];
        valid_n.extend(std::iter::repeat_n(0x01u8, 255));
        for bad_e in [&[0x01u8][..], &[0x02u8][..], &[0x01u8, 0x00, 0x00][..]] {
            let jwks_bad_e = serde_json::json!({
                "keys": [{
                    "kty": "RSA",
                    "alg": "RS256",
                    "kid": "rsa-bad-e",
                    "n": URL_SAFE_NO_PAD.encode(&valid_n),
                    "e": URL_SAFE_NO_PAD.encode(bad_e),
                }]
            });
            let err = KeySet::parse_jwks(&serde_json::to_vec(&jwks_bad_e).expect("json"))
                .expect_err("invalid RSA exponent must be rejected");
            assert_eq!(err.reason, "malformed");
        }
    }

    #[test]
    fn rejects_duplicate_kid_in_jwks() {
        use ed25519_dalek::SigningKey;

        let vk1 = SigningKey::from_bytes(&[1u8; 32]).verifying_key();
        let vk2 = SigningKey::from_bytes(&[2u8; 32]).verifying_key();
        let jwks = serde_json::json!({
            "keys": [
                {
                    "kty": "OKP",
                    "crv": "Ed25519",
                    "alg": "EdDSA",
                    "kid": "dup-kid",
                    "x": URL_SAFE_NO_PAD.encode(vk1.to_bytes()),
                },
                {
                    "kty": "OKP",
                    "crv": "Ed25519",
                    "alg": "EdDSA",
                    "kid": "dup-kid",
                    "x": URL_SAFE_NO_PAD.encode(vk2.to_bytes()),
                }
            ]
        });
        let err = KeySet::parse_jwks(&serde_json::to_vec(&jwks).expect("json"))
            .expect_err("duplicate kid in JWKS must be rejected");
        assert_eq!(err.reason, "malformed");
    }

    #[test]
    fn rejects_duplicate_kid_and_too_many_signatures_in_envelope() {
        let (ks, env) = make_signed_ed25519_case("2026-04-01T12:00:00Z");
        let sig0 = env["signatures"][0].clone();

        // Duplicate kid in envelope
        let mut dup_env = env.clone();
        dup_env["signatures"] = serde_json::json!([sig0.clone(), sig0.clone()]);
        let err = ks
            .verify_envelope(
                &serde_json::to_vec(&dup_env).expect("json"),
                &VerifyOptions::default(),
            )
            .expect_err("duplicate kid in envelope must be rejected");
        assert_eq!(err.reason, "malformed");

        // > 16 signatures in envelope
        let mut many = vec![sig0.clone()];
        for i in 1..=MAX_SIGNATURES {
            many.push(serde_json::json!({
                "alg": "EdDSA",
                "kid": format!("extra-kid-{i}"),
                "sig": sig0["sig"],
            }));
        }
        assert_eq!(many.len(), MAX_SIGNATURES + 1);
        let mut too_many_env = env;
        too_many_env["signatures"] = serde_json::Value::Array(many);
        let err = ks
            .verify_envelope(
                &serde_json::to_vec(&too_many_env).expect("json"),
                &VerifyOptions::default(),
            )
            .expect_err(">16 signatures must be rejected");
        assert_eq!(err.reason, "malformed");
    }

    #[test]
    fn validates_issued_at_as_rfc3339() {
        for bad in [
            "not-a-date",
            "2026-04-01",
            "2026-02-29T00:00:00Z",
            "2026-13-01T00:00:00Z",
            "2026-04-01T12:00:00",
            "2026-04-01T12:00:00+25:00",
        ] {
            let (ks, env) = make_signed_ed25519_case(bad);
            let err = ks
                .verify_envelope(
                    &serde_json::to_vec(&env).expect("json"),
                    &VerifyOptions::default(),
                )
                .expect_err("invalid issuedAt must be rejected");
            assert_eq!(err.reason, "malformed", "issuedAt={bad}");
        }

        let (ks, env) = make_signed_ed25519_case("2026-04-01T12:34:56.789+02:00");
        let vm = ks
            .verify_envelope(
                &serde_json::to_vec(&env).expect("json"),
                &VerifyOptions::default(),
            )
            .expect("valid RFC 3339 issuedAt must succeed");
        assert_eq!(vm.payload.issued_at, "2026-04-01T12:34:56.789+02:00");
    }

    #[test]
    fn ct_eq_works() {
        assert!(ct_eq(b"abc", b"abc"));
        assert!(!ct_eq(b"abc", b"abd"));
        assert!(!ct_eq(b"abc", b"ab"));
    }
}
