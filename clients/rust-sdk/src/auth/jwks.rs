//! JWKS Cache and JWT Token Validation
//!
//! Fetches FlowCatalyst's public keys via OIDC discovery and validates
//! JWT access tokens: RS256, and ML-DSA-65 (FIPS 204, RFC 9964; RustCrypto's
//! `ml-dsa`). EdDSA access tokens are not supported by this SDK and are
//! refused, as is every other algorithm.

use base64::Engine as _;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use chrono::{DateTime, Utc};
use jsonwebtoken::{Algorithm, DecodingKey, Validation, decode};
use ml_dsa::signature::Verifier as _;
use ml_dsa::{EncodedSignature, EncodedVerifyingKey, MlDsa65, Signature, VerifyingKey};
use serde::Deserialize;
use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use tokio::sync::RwLock;

use super::AuthError;
use super::claims::{AccessTokenClaims, AuthContext};
use jsonwebtoken::errors::ErrorKind;
use std::time::Duration;

/// JWKS response from the provider.
#[derive(Debug, Clone, Deserialize)]
pub struct Jwks {
    pub keys: Vec<JwkKey>,
}

/// Individual JWK key.
#[derive(Debug, Clone, Deserialize)]
pub struct JwkKey {
    /// Key type (e.g., "RSA")
    pub kty: String,
    /// Key usage (e.g., "sig")
    #[serde(rename = "use")]
    pub key_use: Option<String>,
    /// Key ID
    pub kid: Option<String>,
    /// Algorithm (e.g., "RS256")
    pub alg: Option<String>,
    /// RSA modulus (base64url)
    pub n: Option<String>,
    /// RSA exponent (base64url)
    pub e: Option<String>,
    /// ML-DSA public key (`kty` `AKP`, RFC 9964): the raw key, base64url.
    #[serde(rename = "pub", default)]
    pub public_key: Option<String>,
    /// Private key material (`priv`). A published key set never carries it;
    /// an AKP key that does is refused.
    #[serde(rename = "priv", default)]
    pub private_key: Option<String>,
}

/// RFC 9964: the JWS `alg` and JWK `alg` of ML-DSA-65.
const ML_DSA_65: &str = "ML-DSA-65";
/// ML-DSA-65 public key and signature sizes (FIPS 204, table 2).
const ML_DSA_65_PUBLIC_KEY_BYTES: usize = 1952;
const ML_DSA_65_SIGNATURE_BYTES: usize = 3309;

/// Partial OIDC discovery document.
#[derive(Debug, Deserialize)]
struct DiscoveryDoc {
    jwks_uri: String,
    #[serde(default)]
    #[allow(dead_code)]
    issuer: Option<String>,
}

/// Cached JWKS entry.
#[derive(Debug)]
struct CachedJwks {
    jwks: Jwks,
    fetched_at: DateTime<Utc>,
}

/// JWKS cache with per-issuer TTL.
///
/// Automatically discovers and caches FlowCatalyst's public keys
/// via the `.well-known/openid-configuration` endpoint.
pub struct JwksCache {
    cache: Arc<RwLock<HashMap<String, CachedJwks>>>,
    http_client: reqwest::Client,
    ttl_secs: i64,
    /// Unix seconds of the last forced refetch (unknown `kid`) per issuer.
    forced_at: Mutex<HashMap<String, i64>>,
    /// Minimum seconds between forced refetches per issuer.
    forced_interval_secs: i64,
    /// Clock in unix seconds; injectable so tests need no sleeps.
    clock: Arc<dyn Fn() -> i64 + Send + Sync>,
}

impl std::fmt::Debug for JwksCache {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("JwksCache")
            .field("ttl_secs", &self.ttl_secs)
            .field("forced_interval_secs", &self.forced_interval_secs)
            .finish_non_exhaustive()
    }
}

/// Default minimum gap between forced JWKS refetches for one issuer.
const FORCED_REFETCH_INTERVAL_SECS: i64 = 60;

impl JwksCache {
    /// Create a new JWKS cache with the given TTL (in seconds).
    pub fn new(ttl_secs: i64) -> Self {
        Self {
            cache: Arc::new(RwLock::new(HashMap::new())),
            http_client: reqwest::Client::builder()
                .timeout(Duration::from_secs(15))
                .build()
                .unwrap_or_default(),
            ttl_secs,
            forced_at: Mutex::new(HashMap::new()),
            forced_interval_secs: FORCED_REFETCH_INTERVAL_SECS,
            clock: Arc::new(|| Utc::now().timestamp()),
        }
    }

    /// Set the minimum seconds between forced refetches (unknown `kid`) for
    /// one issuer. Default 60.
    pub fn with_forced_refetch_interval(mut self, secs: i64) -> Self {
        self.forced_interval_secs = secs;
        self
    }

    /// Get the JWKS for a token whose `kid` is not in the cached set.
    ///
    /// At most one forced refetch per issuer per forced-refetch interval (the
    /// attempt is stamped whether or not it succeeds). Inside the window the
    /// cached set is returned with no network call; a failed refetch keeps
    /// the previously cached set until its normal expiry.
    pub async fn get_jwks_for_unknown_kid(&self, issuer_url: &str) -> Result<Jwks, AuthError> {
        let now = (self.clock)();
        let allowed = {
            let mut forced = self.forced_at.lock().unwrap_or_else(|e| e.into_inner());
            match forced.get(issuer_url) {
                Some(last) if now - *last < self.forced_interval_secs => false,
                _ => {
                    forced.insert(issuer_url.to_string(), now);
                    true
                }
            }
        };
        if !allowed {
            return self.get_jwks(issuer_url).await;
        }

        match self.fetch_jwks(issuer_url).await {
            Ok(jwks) => {
                let mut cache = self.cache.write().await;
                cache.insert(
                    issuer_url.to_string(),
                    CachedJwks {
                        jwks: jwks.clone(),
                        fetched_at: Utc::now(),
                    },
                );
                Ok(jwks)
            }
            Err(err) => {
                // Keep the previously cached set (not dropped) on failure.
                let cache = self.cache.read().await;
                match cache.get(issuer_url) {
                    Some(entry) => Ok(entry.jwks.clone()),
                    None => Err(err),
                }
            }
        }
    }

    /// Get JWKS for an issuer, fetching from network if not cached or expired.
    pub async fn get_jwks(&self, issuer_url: &str) -> Result<Jwks, AuthError> {
        // Check cache
        {
            let cache = self.cache.read().await;
            if let Some(entry) = cache.get(issuer_url) {
                let age = (Utc::now() - entry.fetched_at).num_seconds();
                if age < self.ttl_secs {
                    return Ok(entry.jwks.clone());
                }
            }
        }

        // Fetch fresh
        let jwks = self.fetch_jwks(issuer_url).await?;

        // Store
        {
            let mut cache = self.cache.write().await;
            cache.insert(
                issuer_url.to_string(),
                CachedJwks {
                    jwks: jwks.clone(),
                    fetched_at: Utc::now(),
                },
            );
        }

        Ok(jwks)
    }

    /// Fetch JWKS via OIDC discovery.
    async fn fetch_jwks(&self, issuer_url: &str) -> Result<Jwks, AuthError> {
        let base = issuer_url.trim_end_matches('/');
        let discovery_url = format!("{}/.well-known/openid-configuration", base);

        let discovery: DiscoveryDoc = self
            .http_client
            .get(&discovery_url)
            .send()
            .await
            .map_err(|e| {
                AuthError::Discovery(format!(
                    "Failed to fetch discovery from {}: {}",
                    discovery_url, e
                ))
            })?
            .json()
            .await
            .map_err(|e| AuthError::Discovery(format!("Failed to parse discovery: {}", e)))?;

        let jwks: Jwks = self
            .http_client
            .get(&discovery.jwks_uri)
            .send()
            .await
            .map_err(|e| {
                AuthError::Discovery(format!(
                    "Failed to fetch JWKS from {}: {}",
                    discovery.jwks_uri, e
                ))
            })?
            .json()
            .await
            .map_err(|e| AuthError::Discovery(format!("Failed to parse JWKS: {}", e)))?;

        if jwks.keys.is_empty() {
            return Err(AuthError::Discovery(format!(
                "the JWKS of {issuer_url} contains no keys"
            )));
        }
        Ok(jwks)
    }

    /// Invalidate cached JWKS for a specific issuer (forces re-fetch on next use).
    pub async fn invalidate(&self, issuer_url: &str) {
        let mut cache = self.cache.write().await;
        cache.remove(issuer_url);
    }
}

impl Default for JwksCache {
    fn default() -> Self {
        Self::new(3600) // 1 hour
    }
}

/// Validates JWT access tokens issued by a FlowCatalyst OIDC server.
///
/// Uses JWKS auto-discovery to fetch and cache the server's public keys,
/// then validates token signatures, expiry, issuer, and audience.
///
/// # Example
///
/// ```ignore
/// use flowcatalyst_sdk::auth::{TokenValidator, TokenValidatorConfig};
///
/// let validator = TokenValidator::new(TokenValidatorConfig {
///     issuer_url: "https://auth.flowcatalyst.io".to_string(),
///     audience: "my-app".to_string(),
///     ..Default::default()
/// });
///
/// // Validate a Bearer token
/// let auth_ctx = validator.validate("eyJ...").await?;
/// println!("Hello, {}", auth_ctx.name());
///
/// if auth_ctx.has_role("admin") {
///     // Authorized
/// }
/// ```
pub struct TokenValidator {
    config: TokenValidatorConfig,
    jwks_cache: JwksCache,
    /// Clock in unix seconds for the `exp` check; injectable for tests.
    clock: Arc<dyn Fn() -> i64 + Send + Sync>,
}

impl std::fmt::Debug for TokenValidator {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("TokenValidator")
            .field("config", &self.config)
            .field("jwks_cache", &self.jwks_cache)
            .finish_non_exhaustive()
    }
}

/// Configuration for the token validator.
#[derive(Debug, Clone)]
pub struct TokenValidatorConfig {
    /// FlowCatalyst OIDC server URL (e.g., `"https://auth.flowcatalyst.io"`)
    pub issuer_url: String,

    /// Expected audience claim (your application identifier)
    pub audience: String,

    /// JWKS cache TTL in seconds (default: 3600 = 1 hour)
    pub jwks_ttl_secs: i64,

    /// Allowed clock skew in seconds for exp/nbf validation (default: 60)
    pub clock_skew_secs: u64,
}

impl Default for TokenValidatorConfig {
    fn default() -> Self {
        Self {
            issuer_url: String::new(),
            audience: "flowcatalyst".to_string(),
            jwks_ttl_secs: 3600,
            clock_skew_secs: 60,
        }
    }
}

impl TokenValidator {
    /// Create a new token validator.
    pub fn new(config: TokenValidatorConfig) -> Self {
        let jwks_cache = JwksCache::new(config.jwks_ttl_secs);
        Self {
            config,
            jwks_cache,
            clock: Arc::new(|| Utc::now().timestamp()),
        }
    }

    /// Replace the clock used for the `exp` check (unix seconds). For tests.
    #[doc(hidden)]
    pub fn with_clock(mut self, clock: impl Fn() -> i64 + Send + Sync + 'static) -> Self {
        self.clock = Arc::new(clock);
        self
    }

    /// Validate a JWT access token and return an [`AuthContext`].
    ///
    /// Performs:
    /// 1. Read the JWS header: `alg` must be `RS256` or `ML-DSA-65` (anything
    ///    else, EdDSA included, is refused before any key is looked up)
    /// 2. Fetch JWKS from the issuer (cached), find the key named by `kid`
    /// 3. Verify the signature with a key of the matching kind (RSA for
    ///    RS256; an `AKP` key whose `alg` is `ML-DSA-65` for ML-DSA-65)
    /// 4. Validate claims: `iss`, `aud`, `exp`
    /// 5. Return parsed [`AuthContext`] with claims
    pub async fn validate(&self, token: &str) -> Result<AuthContext, AuthError> {
        match peek_alg(token)?.as_str() {
            "RS256" => self.validate_rs256(token).await,
            ML_DSA_65 => self.validate_ml_dsa_65(token).await,
            other => Err(AuthError::InvalidToken(format!(
                "token alg {other:?} is not accepted (RS256 and ML-DSA-65 only)"
            ))),
        }
    }

    /// `exp` against the clock, with the configured leeway (RFC 7519 §4.1.4:
    /// a token is expired once `now - leeway >= exp`).
    fn check_exp(&self, exp: i64) -> Result<(), AuthError> {
        let leeway = i64::try_from(self.config.clock_skew_secs).unwrap_or(i64::MAX);
        if (self.clock)().saturating_sub(leeway) >= exp {
            return Err(AuthError::TokenExpired);
        }
        Ok(())
    }

    /// `nbf` against the clock, with the configured leeway (RFC 7519 §4.1.5:
    /// a token is not yet valid when `nbf > now + leeway`). `0` means omitted.
    fn check_nbf(&self, nbf: i64) -> Result<(), AuthError> {
        if nbf != 0 {
            let leeway = i64::try_from(self.config.clock_skew_secs).unwrap_or(i64::MAX);
            if nbf > (self.clock)().saturating_add(leeway) {
                return Err(AuthError::InvalidToken(
                    "token is not yet valid (nbf)".to_string(),
                ));
            }
        }
        Ok(())
    }

    /// Enforce the access-token `token_use` allowlist matching Go/TS/Laravel:
    /// absent, `"api"`, or `"identity"` only (rejects `"field"`,
    /// `"client_assertion"`, etc.).
    fn check_token_use(token_use: Option<&str>) -> Result<(), AuthError> {
        match token_use {
            None | Some("api") | Some("identity") => Ok(()),
            Some(other) => Err(AuthError::InvalidToken(format!(
                "token_use {other:?} is not an accepted access token class"
            ))),
        }
    }

    /// Fetch the JWKS and find the key for `kid`, refetching once (rate
    /// limited) when the `kid` is unknown (a rotation the cache has not seen).
    async fn key_for(&self, kid: Option<&str>) -> Result<JwkKey, AuthError> {
        let mut jwks = self.jwks_cache.get_jwks(&self.config.issuer_url).await?;
        if let Some(wanted) = kid
            && !jwks.keys.iter().any(|k| k.kid.as_deref() == Some(wanted))
        {
            jwks = self
                .jwks_cache
                .get_jwks_for_unknown_kid(&self.config.issuer_url)
                .await?;
        }
        self.find_key(&jwks, kid).cloned()
    }

    /// ML-DSA-65 (FIPS 204, pure, empty context) over the JWS signing input.
    async fn validate_ml_dsa_65(&self, token: &str) -> Result<AuthContext, AuthError> {
        let bad = |m: &str| AuthError::InvalidToken(m.to_string());
        let mut parts = token.split('.');
        let (Some(h), Some(p), Some(sig), None) =
            (parts.next(), parts.next(), parts.next(), parts.next())
        else {
            return Err(bad("token is not a compact JWS"));
        };
        let header: serde_json::Value = serde_json::from_slice(&decode_segment(h)?)
            .map_err(|_| bad("token header is not JSON"))?;
        // RFC 7515 §4.1.11: this verifier understands no critical header
        // extensions, and an empty or non-array "crit" is also invalid.
        if header.get("crit").is_some() {
            return Err(bad("unsupported critical JWS header parameter (crit)"));
        }
        // A kid is required: ML-DSA keys are named, never guessed.
        let kid = header
            .get("kid")
            .and_then(|k| k.as_str())
            .filter(|k| !k.is_empty())
            .ok_or_else(|| bad("ML-DSA-65 token has no kid"))?;
        let key = self.key_for(Some(kid)).await?;

        // The key must be an AKP key that says it is ML-DSA-65 (RFC 9964), is a
        // public key only, and holds exactly the 1952 raw bytes.
        if key.kty != "AKP" || key.alg.as_deref() != Some(ML_DSA_65) {
            return Err(bad("the key named by kid is not an ML-DSA-65 key"));
        }
        if key.private_key.is_some() {
            return Err(bad("ML-DSA key carries private key material"));
        }
        let raw_pub = decode_segment(
            key.public_key
                .as_deref()
                .ok_or_else(|| bad("ML-DSA JWK has no pub"))?,
        )?;
        if raw_pub.len() != ML_DSA_65_PUBLIC_KEY_BYTES {
            return Err(bad("ML-DSA-65 public key is not 1952 bytes"));
        }
        let raw_sig = decode_segment(sig)?;
        if raw_sig.len() != ML_DSA_65_SIGNATURE_BYTES {
            return Err(bad("ML-DSA-65 signature is not 3309 bytes"));
        }
        let enc_key = EncodedVerifyingKey::<MlDsa65>::try_from(raw_pub.as_slice())
            .map_err(|_| bad("ML-DSA-65 public key is not 1952 bytes"))?;
        let verifying_key = VerifyingKey::<MlDsa65>::decode(&enc_key);
        let enc_sig = EncodedSignature::<MlDsa65>::try_from(raw_sig.as_slice())
            .map_err(|_| bad("ML-DSA-65 signature is not 3309 bytes"))?;
        let signature = Signature::<MlDsa65>::decode(&enc_sig)
            .ok_or_else(|| bad("invalid ML-DSA-65 signature"))?;
        let signing_input = format!("{h}.{p}");
        // `Verifier::verify` is pure ML-DSA with the empty context.
        verifying_key
            .verify(signing_input.as_bytes(), &signature)
            .map_err(|_| bad("invalid signature"))?;

        // The signature holds: now the claims.
        let payload = decode_segment(p)?;
        let raw_claims: serde_json::Value =
            serde_json::from_slice(&payload).map_err(|_| bad("token payload is not JSON"))?;
        if raw_claims.get("iss").and_then(|v| v.as_str()) != Some(self.config.issuer_url.as_str()) {
            return Err(bad("Invalid issuer"));
        }
        let aud_ok = match raw_claims.get("aud") {
            Some(serde_json::Value::String(a)) => *a == self.config.audience,
            Some(serde_json::Value::Array(a)) => a
                .iter()
                .any(|v| v.as_str() == Some(self.config.audience.as_str())),
            _ => false,
        };
        if !aud_ok {
            return Err(bad("Invalid audience"));
        }
        let claims: AccessTokenClaims = serde_json::from_value(raw_claims)
            .map_err(|e| AuthError::InvalidToken(format!("invalid claims: {e}")))?;
        self.check_exp(claims.exp)?;
        self.check_nbf(claims.nbf)?;
        Self::check_token_use(claims.token_use.as_deref())?;
        Ok(AuthContext::new(claims, token.to_string()))
    }

    async fn validate_rs256(&self, token: &str) -> Result<AuthContext, AuthError> {
        // Decode header to get kid
        let header = jsonwebtoken::decode_header(token)
            .map_err(|e| AuthError::InvalidToken(format!("Invalid JWT header: {}", e)))?;

        let kid = header.kid.as_deref();

        // Fetch JWKS (cached), refetching once on an unknown kid.
        let key = self.key_for(kid).await?;
        if key.kty != "RSA" {
            return Err(AuthError::InvalidToken(
                "the key named by kid is not an RSA key".to_string(),
            ));
        }

        // Build decoding key from RSA components
        let n = key
            .n
            .as_deref()
            .ok_or_else(|| AuthError::InvalidToken("JWK missing RSA modulus (n)".to_string()))?;
        let e = key
            .e
            .as_deref()
            .ok_or_else(|| AuthError::InvalidToken("JWK missing RSA exponent (e)".to_string()))?;

        let decoding_key = DecodingKey::from_rsa_components(n, e)
            .map_err(|e| AuthError::InvalidToken(format!("Invalid RSA components: {}", e)))?;

        // Validate
        let mut validation = Validation::new(Algorithm::RS256);
        validation.set_issuer(&[&self.config.issuer_url]);
        validation.set_audience(&[&self.config.audience]);
        validation.leeway = self.config.clock_skew_secs;
        // `exp` and `nbf` are checked below against the validator's clock,
        // matching `validate_ml_dsa_65` (with RFC 7519 `>=` expiry boundary).
        validation.validate_exp = false;
        validation.validate_nbf = false;

        let token_data =
            decode::<AccessTokenClaims>(token, &decoding_key, &validation).map_err(|e| match e
                .kind()
            {
                ErrorKind::ExpiredSignature => AuthError::TokenExpired,
                ErrorKind::InvalidAudience => {
                    AuthError::InvalidToken(format!("Invalid audience: {}", e))
                }
                ErrorKind::InvalidIssuer => {
                    AuthError::InvalidToken(format!("Invalid issuer: {}", e))
                }
                _ => AuthError::InvalidToken(format!("{}", e)),
            })?;

        self.check_exp(token_data.claims.exp)?;
        self.check_nbf(token_data.claims.nbf)?;
        Self::check_token_use(token_data.claims.token_use.as_deref())?;
        Ok(AuthContext::new(token_data.claims, token.to_string()))
    }

    /// Validate a token from an `Authorization: Bearer <token>` header value.
    pub async fn validate_bearer(&self, auth_header: &str) -> Result<AuthContext, AuthError> {
        let token = auth_header
            .strip_prefix("Bearer ")
            .ok_or_else(|| AuthError::InvalidToken("Missing 'Bearer ' prefix".to_string()))?;

        self.validate(token).await
    }

    /// The key named by `kid` (no fallback to another key), or, for a token
    /// without a `kid`, the first RSA signing key. Rejects any JWK whose `use`
    /// is present and not `"sig"` (e.g. `"enc"`).
    fn find_key<'a>(&self, jwks: &'a Jwks, kid: Option<&str>) -> Result<&'a JwkKey, AuthError> {
        // If kid is specified, find exact match
        if let Some(kid) = kid {
            if let Some(key) = jwks.keys.iter().find(|k| k.kid.as_deref() == Some(kid)) {
                if !key_use_allows_signing(key) {
                    return Err(AuthError::InvalidToken(format!(
                        "JWK with kid {kid:?} is not a signing key (use={:?})",
                        key.key_use.as_deref().unwrap_or("")
                    )));
                }
                return Ok(key);
            }
            return Err(AuthError::InvalidToken(format!(
                "no JWK with kid {kid:?} in the issuer's key set"
            )));
        }

        // Find first RSA signing key
        jwks.keys
            .iter()
            .find(|k| k.kty == "RSA" && key_use_allows_signing(k) && k.n.is_some() && k.e.is_some())
            .ok_or_else(|| AuthError::InvalidToken("No suitable RSA key found in JWKS".to_string()))
    }

    /// Force refresh of cached JWKS (e.g., after key rotation).
    pub async fn refresh_jwks(&self) {
        self.jwks_cache.invalidate(&self.config.issuer_url).await;
    }
}

/// A JWK may verify signatures only when `use` is omitted or `"sig"` (RFC 7517 §4.2).
fn key_use_allows_signing(key: &JwkKey) -> bool {
    matches!(key.key_use.as_deref(), None | Some("sig"))
}

/// The `alg` of a compact JWS's protected header, read before any key is looked up.
fn peek_alg(token: &str) -> Result<String, AuthError> {
    let head = token
        .split('.')
        .next()
        .ok_or_else(|| AuthError::InvalidToken("token is not a compact JWS".to_string()))?;
    let header: serde_json::Value = serde_json::from_slice(&decode_segment(head)?)
        .map_err(|_| AuthError::InvalidToken("token header is not JSON".to_string()))?;
    header
        .get("alg")
        .and_then(|a| a.as_str())
        .map(str::to_string)
        .ok_or_else(|| AuthError::InvalidToken("token header has no alg".to_string()))
}

/// Canonical base64url (no padding, spare bits zero): a lenient decode would
/// let a token verify in a spelling the platform never issued.
fn decode_segment(seg: &str) -> Result<Vec<u8>, AuthError> {
    URL_SAFE_NO_PAD
        .decode(seg)
        .map_err(|_| AuthError::InvalidToken("segment is not canonical base64url".to_string()))
}

/// Validates tokens using a shared HMAC secret (HS256).
///
/// Use this for development or when your app shares a secret with FlowCatalyst
/// instead of using JWKS-based RS256 validation.
///
/// # Example
///
/// ```ignore
/// use flowcatalyst_sdk::auth::HmacTokenValidator;
///
/// let validator = HmacTokenValidator::new(
///     "your-shared-secret",
///     "flowcatalyst",  // issuer
///     "flowcatalyst",  // audience
/// );
///
/// let ctx = validator.validate("eyJ...")?;
/// ```
pub struct HmacTokenValidator {
    decoding_key: DecodingKey,
    issuer: String,
    audience: String,
}

impl std::fmt::Debug for HmacTokenValidator {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("HmacTokenValidator")
            .field("issuer", &self.issuer)
            .field("audience", &self.audience)
            .finish_non_exhaustive()
    }
}

impl HmacTokenValidator {
    /// Create a new HMAC token validator.
    pub fn new(secret: &str, issuer: &str, audience: &str) -> Self {
        Self {
            decoding_key: DecodingKey::from_secret(secret.as_bytes()),
            issuer: issuer.to_string(),
            audience: audience.to_string(),
        }
    }

    /// Validate a JWT token signed with HS256.
    pub fn validate(&self, token: &str) -> Result<AuthContext, AuthError> {
        let mut validation = Validation::new(Algorithm::HS256);
        validation.set_issuer(&[&self.issuer]);
        validation.set_audience(&[&self.audience]);

        let token_data = decode::<AccessTokenClaims>(token, &self.decoding_key, &validation)
            .map_err(|e| match e.kind() {
                ErrorKind::ExpiredSignature => AuthError::TokenExpired,
                _ => AuthError::InvalidToken(format!("{}", e)),
            })?;

        Ok(AuthContext::new(token_data.claims, token.to_string()))
    }

    /// Validate a token from an `Authorization: Bearer <token>` header value.
    pub fn validate_bearer(&self, auth_header: &str) -> Result<AuthContext, AuthError> {
        let token = auth_header
            .strip_prefix("Bearer ")
            .ok_or_else(|| AuthError::InvalidToken("Missing 'Bearer ' prefix".to_string()))?;

        self.validate(token)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use jsonwebtoken::{EncodingKey, Header, encode};

    // ─── TokenValidatorConfig ───────────────────────────────────────────

    #[test]
    fn token_validator_config_default() {
        let config = TokenValidatorConfig::default();
        assert!(config.issuer_url.is_empty());
        assert_eq!(config.audience, "flowcatalyst");
        assert_eq!(config.jwks_ttl_secs, 3600);
        assert_eq!(config.clock_skew_secs, 60);
    }

    #[test]
    fn token_validator_config_clone() {
        let config = TokenValidatorConfig {
            issuer_url: "https://auth.example.com".to_string(),
            audience: "my-app".to_string(),
            jwks_ttl_secs: 120,
            clock_skew_secs: 30,
        };
        let cloned = config.clone();
        assert_eq!(cloned.issuer_url, "https://auth.example.com");
        assert_eq!(cloned.audience, "my-app");
        assert_eq!(cloned.jwks_ttl_secs, 120);
        assert_eq!(cloned.clock_skew_secs, 30);
    }

    // ─── JwksCache ──────────────────────────────────────────────────────

    #[test]
    fn jwks_cache_default_ttl() {
        let cache = JwksCache::default();
        assert_eq!(cache.ttl_secs, 3600);
    }

    #[test]
    fn jwks_cache_custom_ttl() {
        let cache = JwksCache::new(120);
        assert_eq!(cache.ttl_secs, 120);
    }

    #[tokio::test]
    async fn jwks_cache_invalidate_is_noop_when_empty() {
        let cache = JwksCache::new(60);
        // Should not panic
        cache.invalidate("https://not-cached.example.com").await;
    }

    // ─── L14: unknown-kid refetch is rate-limited ───────────────────────

    use std::sync::atomic::{AtomicBool, AtomicI64, AtomicUsize, Ordering};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    /// A tiny HTTP server: discovery + JWKS. Counts discovery fetches, can be
    /// told to fail, and publishes the kids in `kids`.
    struct FakeIssuer {
        base: String,
        discovery_hits: Arc<AtomicUsize>,
        failing: Arc<AtomicBool>,
        kids: Arc<Mutex<Vec<String>>>,
    }

    async fn fake_issuer(initial: &[&str]) -> FakeIssuer {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let hits = Arc::new(AtomicUsize::new(0));
        let failing = Arc::new(AtomicBool::new(false));
        let kids = Arc::new(Mutex::new(
            initial.iter().map(|k| k.to_string()).collect::<Vec<_>>(),
        ));
        let (b, h, f, k) = (base.clone(), hits.clone(), failing.clone(), kids.clone());
        tokio::spawn(async move {
            loop {
                let (mut sock, _) = listener.accept().await.unwrap();
                let (b, h, f, k) = (b.clone(), h.clone(), f.clone(), k.clone());
                tokio::spawn(async move {
                    // Read the whole request head so closing never resets the connection.
                    let mut req = String::new();
                    let mut buf = [0u8; 2048];
                    while !req.contains("\r\n\r\n") {
                        let n = sock.read(&mut buf).await.unwrap_or(0);
                        if n == 0 {
                            break;
                        }
                        req.push_str(&String::from_utf8_lossy(&buf[..n]));
                    }
                    let (status, body) = if req.contains("openid-configuration") {
                        h.fetch_add(1, Ordering::SeqCst);
                        if f.load(Ordering::SeqCst) {
                            ("500 Internal Server Error", "boom".to_string())
                        } else {
                            ("200 OK", format!(r#"{{"jwks_uri":"{b}/jwks"}}"#))
                        }
                    } else {
                        let keys: Vec<String> = k
                            .lock()
                            .unwrap()
                            .iter()
                            .map(|kid| {
                                format!(r#"{{"kty":"RSA","kid":"{kid}","n":"abc","e":"AQAB"}}"#)
                            })
                            .collect();
                        ("200 OK", format!(r#"{{"keys":[{}]}}"#, keys.join(",")))
                    };
                    let resp = format!(
                        "HTTP/1.1 {status}\r\ncontent-type: application/json\r\ncontent-length: {}\r\nconnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    sock.write_all(resp.as_bytes()).await.ok();
                    sock.shutdown().await.ok();
                });
            }
        });
        FakeIssuer {
            base,
            discovery_hits: hits,
            failing,
            kids,
        }
    }

    fn cache_with_clock(clock: Arc<AtomicI64>) -> JwksCache {
        let mut c = JwksCache::new(3600);
        c.clock = Arc::new(move || clock.load(Ordering::SeqCst));
        c
    }

    fn has_kid(j: &Jwks, kid: &str) -> bool {
        j.keys.iter().any(|k| k.kid.as_deref() == Some(kid))
    }

    /// A token header naming `kid` (alg RS256), unsigned: `validate` refuses
    /// it at key lookup, which is all these tests exercise.
    fn token_for_kid(kid: &str) -> String {
        use base64::Engine;
        let e = base64::engine::general_purpose::URL_SAFE_NO_PAD;
        let h = e.encode(format!(r#"{{"alg":"RS256","typ":"JWT","kid":"{kid}"}}"#));
        let p = e.encode(r#"{"sub":"x"}"#);
        format!("{h}.{p}.c2ln")
    }

    #[tokio::test]
    async fn unknown_kids_inside_window_cause_exactly_one_refetch() {
        let issuer = fake_issuer(&["k1"]).await;
        let clock = Arc::new(AtomicI64::new(1_000_000));
        let validator = TokenValidator {
            config: TokenValidatorConfig {
                issuer_url: issuer.base.clone(),
                ..Default::default()
            },
            jwks_cache: cache_with_clock(clock.clone()),
            clock: Arc::new(|| Utc::now().timestamp()),
        };
        for i in 0..20 {
            let r = validator
                .validate(&token_for_kid(&format!("rogue{i}")))
                .await;
            assert!(r.is_err());
        }
        // 1 initial fill + exactly 1 forced refetch for 20 unknown kids.
        assert_eq!(issuer.discovery_hits.load(Ordering::SeqCst), 2);

        // After the window another refetch is allowed.
        clock.fetch_add(61, Ordering::SeqCst);
        assert!(
            validator
                .validate(&token_for_kid("rogue-later"))
                .await
                .is_err()
        );
        assert_eq!(issuer.discovery_hits.load(Ordering::SeqCst), 3);
    }

    #[tokio::test]
    async fn refetch_after_window_picks_up_a_newly_published_key() {
        let issuer = fake_issuer(&["k1"]).await;
        let clock = Arc::new(AtomicI64::new(1_000_000));
        let cache = cache_with_clock(clock.clone());
        cache.get_jwks(&issuer.base).await.unwrap();

        let first = cache.get_jwks_for_unknown_kid(&issuer.base).await.unwrap();
        assert!(!has_kid(&first, "k2"));

        issuer.kids.lock().unwrap().push("k2".into());
        clock.fetch_add(30, Ordering::SeqCst);
        let inside = cache.get_jwks_for_unknown_kid(&issuer.base).await.unwrap();
        assert!(!has_kid(&inside, "k2"), "inside the window: no refetch");

        clock.fetch_add(31, Ordering::SeqCst);
        let after = cache.get_jwks_for_unknown_kid(&issuer.base).await.unwrap();
        assert!(has_kid(&after, "k2"));
    }

    #[tokio::test]
    async fn failed_forced_refetch_keeps_the_cached_key_set() {
        let issuer = fake_issuer(&["k1"]).await;
        let clock = Arc::new(AtomicI64::new(1_000_000));
        let cache = cache_with_clock(clock);
        cache.get_jwks(&issuer.base).await.unwrap();

        issuer.failing.store(true, Ordering::SeqCst);
        let jwks = cache.get_jwks_for_unknown_kid(&issuer.base).await.unwrap();
        assert!(has_kid(&jwks, "k1"));
        assert_eq!(issuer.discovery_hits.load(Ordering::SeqCst), 2);
        // The cache still serves k1 afterwards.
        assert!(has_kid(&cache.get_jwks(&issuer.base).await.unwrap(), "k1"));
    }

    // ─── JwkKey deserialization ─────────────────────────────────────────

    #[test]
    fn jwk_key_deserialization() {
        let json = r#"{
            "kty": "RSA",
            "use": "sig",
            "kid": "key-1",
            "alg": "RS256",
            "n": "0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM",
            "e": "AQAB"
        }"#;
        let key: JwkKey = serde_json::from_str(json).unwrap();
        assert_eq!(key.kty, "RSA");
        assert_eq!(key.key_use.as_deref(), Some("sig"));
        assert_eq!(key.kid.as_deref(), Some("key-1"));
        assert_eq!(key.alg.as_deref(), Some("RS256"));
        assert_eq!(
            key.n.as_deref(),
            Some("0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM")
        );
        assert_eq!(key.e.as_deref(), Some("AQAB"));
    }

    #[test]
    fn jwk_key_deserialization_minimal() {
        let json = r#"{"kty": "RSA"}"#;
        let key: JwkKey = serde_json::from_str(json).unwrap();
        assert_eq!(key.kty, "RSA");
        assert!(key.key_use.is_none());
        assert!(key.kid.is_none());
        assert!(key.alg.is_none());
        assert!(key.n.is_none());
        assert!(key.e.is_none());
    }

    #[test]
    fn jwks_deserialization() {
        let json = r#"{
            "keys": [
                {"kty": "RSA", "kid": "k1", "n": "abc", "e": "AQAB"},
                {"kty": "RSA", "kid": "k2", "n": "def", "e": "AQAB"}
            ]
        }"#;
        let jwks: Jwks = serde_json::from_str(json).unwrap();
        assert_eq!(jwks.keys.len(), 2);
        assert_eq!(jwks.keys[0].kid.as_deref(), Some("k1"));
        assert_eq!(jwks.keys[1].kid.as_deref(), Some("k2"));
    }

    #[test]
    fn jwks_empty_keys() {
        let json = r#"{"keys": []}"#;
        let jwks: Jwks = serde_json::from_str(json).unwrap();
        assert!(jwks.keys.is_empty());
    }

    // ─── TokenValidator::find_key ───────────────────────────────────────

    fn make_rsa_key(kid: &str) -> JwkKey {
        JwkKey {
            kty: "RSA".to_string(),
            key_use: Some("sig".to_string()),
            kid: Some(kid.to_string()),
            alg: Some("RS256".to_string()),
            n: Some("modulus".to_string()),
            e: Some("AQAB".to_string()),
            public_key: None,
            private_key: None,
        }
    }

    fn make_validator() -> TokenValidator {
        TokenValidator::new(TokenValidatorConfig {
            issuer_url: "https://auth.example.com".to_string(),
            audience: "test".to_string(),
            ..Default::default()
        })
    }

    #[test]
    fn find_key_by_kid_match() {
        let validator = make_validator();
        let jwks = Jwks {
            keys: vec![make_rsa_key("k1"), make_rsa_key("k2")],
        };
        let key = validator.find_key(&jwks, Some("k2")).unwrap();
        assert_eq!(key.kid.as_deref(), Some("k2"));
    }

    /// fc-sdk fell back to the first RSA key; a token naming a key the
    /// issuer does not publish is refused instead (after one JWKS refetch in
    /// `validate`), as the Go SDK's jwx key-set lookup does.
    #[test]
    fn find_key_refuses_an_unknown_kid() {
        let validator = make_validator();
        let jwks = Jwks {
            keys: vec![make_rsa_key("k1")],
        };
        let err = validator.find_key(&jwks, Some("k999")).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn find_key_no_kid_returns_first_rsa() {
        let validator = make_validator();
        let jwks = Jwks {
            keys: vec![make_rsa_key("k1")],
        };
        let key = validator.find_key(&jwks, None).unwrap();
        assert_eq!(key.kid.as_deref(), Some("k1"));
    }

    #[test]
    fn find_key_skips_enc_key() {
        let validator = make_validator();
        let mut enc_key = make_rsa_key("enc");
        enc_key.key_use = Some("enc".to_string());

        let jwks = Jwks {
            keys: vec![enc_key, make_rsa_key("sig")],
        };
        let key = validator.find_key(&jwks, None).unwrap();
        assert_eq!(key.kid.as_deref(), Some("sig"));
    }

    #[test]
    fn find_key_skips_key_without_n() {
        let validator = make_validator();
        let mut incomplete = make_rsa_key("inc");
        incomplete.n = None;

        let jwks = Jwks {
            keys: vec![incomplete, make_rsa_key("complete")],
        };
        let key = validator.find_key(&jwks, None).unwrap();
        assert_eq!(key.kid.as_deref(), Some("complete"));
    }

    #[test]
    fn find_key_skips_key_without_e() {
        let validator = make_validator();
        let mut incomplete = make_rsa_key("inc");
        incomplete.e = None;

        let jwks = Jwks {
            keys: vec![incomplete, make_rsa_key("complete")],
        };
        let key = validator.find_key(&jwks, None).unwrap();
        assert_eq!(key.kid.as_deref(), Some("complete"));
    }

    #[test]
    fn find_key_error_when_no_suitable_key() {
        let validator = make_validator();
        let jwks = Jwks { keys: vec![] };
        let err = validator.find_key(&jwks, None).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn find_key_error_when_only_non_rsa_keys() {
        let validator = make_validator();
        let ec_key = JwkKey {
            kty: "EC".to_string(),
            key_use: Some("sig".to_string()),
            kid: Some("ec1".to_string()),
            alg: Some("ES256".to_string()),
            n: None,
            e: None,
            public_key: None,
            private_key: None,
        };
        let jwks = Jwks { keys: vec![ec_key] };
        let err = validator.find_key(&jwks, None).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    // ─── Shared ML-DSA-65 / RS256 access-token vector ───────────────────
    //
    // clients/rust-sdk/tests/fixtures/wire/mldsa-token.json, read by every
    // SDK. The key set is placed in the validator's cache (its fixed issuer
    // is not reachable), so no network is involved.

    const MLDSA_VECTOR: &str = include_str!("../../tests/fixtures/wire/mldsa-token.json");

    fn vector() -> serde_json::Value {
        serde_json::from_str(MLDSA_VECTOR).unwrap()
    }

    async fn vector_validator(jwks: Jwks) -> TokenValidator {
        let v = vector();
        let issuer = v["issuer"].as_str().unwrap().to_string();
        let now = chrono::DateTime::parse_from_rfc3339(v["now"].as_str().unwrap())
            .unwrap()
            .timestamp();
        let validator = TokenValidator::new(TokenValidatorConfig {
            issuer_url: issuer.clone(),
            audience: issuer.clone(),
            ..Default::default()
        })
        .with_clock(move || now);
        validator.jwks_cache.cache.write().await.insert(
            issuer,
            CachedJwks {
                jwks,
                fetched_at: Utc::now(),
            },
        );
        validator
    }

    fn vector_jwks() -> Jwks {
        serde_json::from_value(vector()["jwks"].clone()).unwrap()
    }

    fn vector_token(name: &str) -> String {
        vector()["cases"]
            .as_array()
            .unwrap()
            .iter()
            .find(|c| c["name"] == name)
            .unwrap()["token"]
            .as_str()
            .unwrap()
            .to_string()
    }

    #[tokio::test]
    async fn vector_cases() {
        let validator = vector_validator(vector_jwks()).await;
        let cases = vector()["cases"].as_array().unwrap().clone();
        assert_eq!(cases.len(), 9);
        for c in cases {
            let name = c["name"].as_str().unwrap();
            let got = validator.validate(c["token"].as_str().unwrap()).await;
            match c["expect"].as_str().unwrap() {
                "valid" => {
                    let ctx = got.unwrap_or_else(|e| panic!("{name}: {e}"));
                    assert_eq!(ctx.claims.sub, "prn_VECTOR1", "{name}");
                }
                "expired" => assert!(
                    matches!(got, Err(AuthError::TokenExpired)),
                    "{name}: {got:?}"
                ),
                _ => assert!(
                    matches!(got, Err(AuthError::InvalidToken(_))),
                    "{name}: {got:?}"
                ),
            }
        }
    }

    #[tokio::test]
    async fn other_algorithms_are_refused_before_any_key_lookup() {
        let validator = vector_validator(vector_jwks()).await;
        let err = validator
            .validate(&vector_token("eddsa_header"))
            .await
            .unwrap_err();
        assert!(err.to_string().contains("is not accepted"), "{err}");
        for alg in ["HS256", "ES256", "PS256", "none", "ML-DSA-44", "ML-DSA-87"] {
            let h = URL_SAFE_NO_PAD.encode(format!(r#"{{"alg":"{alg}","kid":"vec-mldsa-1"}}"#));
            let tok = format!("{h}.e30.AAAA");
            let err = validator.validate(&tok).await.unwrap_err();
            assert!(err.to_string().contains("is not accepted"), "{alg}: {err}");
        }
    }

    #[tokio::test]
    async fn ml_dsa_key_must_be_a_strict_akp_public_key() {
        let token = vector_token("valid_ml_dsa_65");
        let mutate = |f: &dyn Fn(&mut JwkKey)| {
            let mut jwks = vector_jwks();
            let k = jwks.keys.iter_mut().find(|k| k.kty == "AKP").unwrap();
            f(k);
            jwks
        };
        let cases: Vec<(&str, Jwks)> = vec![
            ("no alg", mutate(&|k| k.alg = None)),
            ("other alg", mutate(&|k| k.alg = Some("ML-DSA-87".into()))),
            (
                "priv present",
                mutate(&|k| k.private_key = Some("AAAA".into())),
            ),
            ("no pub", mutate(&|k| k.public_key = None)),
            (
                "pub 1951 bytes",
                mutate(&|k| {
                    let raw = URL_SAFE_NO_PAD
                        .decode(k.public_key.as_ref().unwrap())
                        .unwrap();
                    k.public_key = Some(URL_SAFE_NO_PAD.encode(&raw[..1951]));
                }),
            ),
            (
                "pub 1953 bytes",
                mutate(&|k| {
                    let mut raw = URL_SAFE_NO_PAD
                        .decode(k.public_key.as_ref().unwrap())
                        .unwrap();
                    raw.push(0);
                    k.public_key = Some(URL_SAFE_NO_PAD.encode(&raw));
                }),
            ),
            ("wrong kty", mutate(&|k| k.kty = "RSA".into())),
        ];
        for (label, jwks) in cases {
            let validator = vector_validator(jwks).await;
            let got = validator.validate(&token).await;
            assert!(
                matches!(got, Err(AuthError::InvalidToken(_))),
                "{label}: {got:?}"
            );
        }
        // Control: the unmutated key set verifies it.
        assert!(
            vector_validator(vector_jwks())
                .await
                .validate(&token)
                .await
                .is_ok()
        );
    }

    #[tokio::test]
    async fn ml_dsa_signature_length_is_checked_before_verification() {
        let validator = vector_validator(vector_jwks()).await;
        for name in [
            "ml_dsa_65_signature_of_3308_bytes",
            "ml_dsa_65_signature_of_3310_bytes",
        ] {
            let err = validator.validate(&vector_token(name)).await.unwrap_err();
            assert!(err.to_string().contains("3309 bytes"), "{name}: {err}");
        }
    }

    #[tokio::test]
    async fn key_kind_must_match_the_token_alg() {
        let validator = vector_validator(vector_jwks()).await;
        let err = validator
            .validate(&vector_token("rs256_token_naming_the_ml_dsa_key"))
            .await
            .unwrap_err();
        assert!(err.to_string().contains("not an RSA key"), "{err}");
        let err = validator
            .validate(&vector_token("ml_dsa_65_token_naming_the_rsa_key"))
            .await
            .unwrap_err();
        assert!(err.to_string().contains("not an ML-DSA-65 key"), "{err}");
    }

    // ─── M2: nbf, token_use, key use, crit, exp boundary ────────────────

    /// Public, test-only RSA-2048 fixture key (matches tests/token_spelling.rs).
    const TEST_RSA_KEY: &str = "-----BEGIN PRIVATE KEY-----
MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQCwjyq4QciYbnQD
QZOSsL6iwzyTMwAANR/QLqrW1IQb2cRNEN/J+W45cy5I8KkqA/d3IYSvU77VRLwK
wiswzbu5YXI927bMAzuyztDoSL+rP5+O1OXgoTmdTju6ayOD3ka+RVfSVL/J6k77
WITqnT18cVbIJq8hqJjbWXcQR+Uv57IW8fcFGiPveJqHUDn8e5L5yEKObCy7w7Cp
+ZU7TepPHl3lbhfncA5nx0x2YCrtUhGyooCISecb49zaujoC778Lgd94yWt2IJzH
6KcSfRlG3EWGHt6vIXkosQcpjHjxE7CEehDwKspnMz2rYnEQQf82ldFXF9Y/blqZ
N1YMFOSvAgMBAAECggEAFNjtcruUblM/GudSVSl4yQqD4N75FWKFyB91MqVTQrVF
lX1JlLVWti0104z/HHlCw2v6GSL/+c9XjhmmiekGTSRcHeu55ir3kJcVBGhv9qOD
jpTwM8Q1uQT0zn/kvfxanrrcsiF+/TN6cfkzcJRydHrZhAv1So8ixWZcmwKHkE6j
1flDhPpRzVdf7/4LAg6xn5mnCD25iMoHlO/3QcrefEOYgg2oD6NqHOLxy5Ky2C9i
ZqzBAONs0TOVt+AcLuAlYmOHkCY+rzqwAJjl1t/JLUJp5PlCq6Ah1663Scic7pQB
XASrrMOLD0uc2uHoOERCr9SX1hm2x1KIszIdMYpGwQKBgQDtzIAs/igTct5kQWHs
uuDBN6Evw8mAMTMO8Nf9oAZqtPmUqq/apVsRYw9H9M3FWHxYaSjEeNIOq0kG3XBm
gKv5P315NhXv9SuKkeOmagCyAXozRRncFCgWSnbfakDCHo/IxrCGXEDT+OPo4wkQ
UJpFTxLXLAn08d/FJBXiXVfFIQKBgQC+ErhQmNIad3gEmteV3jmfsg357aqWiSVV
l2cJOrg4zVdMgrw6gKhSb/gNjbJXGze3KvUspodZQG9hN3D4q+d3EOWaBcUypwLs
w4PKqiysiEcMmFyzT7rjxd8PLDz9syfRYIn6kXg7en6zIJY8CGimuYpVHCCFM4h5
Ux4QjA2fzwKBgANMW9bD67BhXn5Lfd03tlhXui+capYRmKCzbHuDFbOzMOcD+w5w
TrQOCK850QTUtlzPkJYxCtDTRV8IAUAatsftPoNI4cMDRohUf7DWNY5CgPxnD/XC
fc/ZVo7AvYczv1DMmLQ0YV3PTPH0/DIyvAEMGLnNTZINLMpiNr9+BfKhAoGABVed
WpaRATFubCK2AH5YfEaS4f1uGAEOzZMN0FKYLvCGjZ33EGXhVT/UZv0ekBgxvrI0
ZebgUv/eoYrfX/3k6ZHOAkA7RKsxB9qO77lMvCSwaog1wsxw4koDdPe3VyIb8mSW
PDaufG169inqTxGlb1ozqyS5PUUvhslxROHK2D0CgYEA2IDwFBAhO41i+LCiQmBu
uCH7s8GgHkWJsC6ys2c4kKkGolMubozsdeYe5i0ce6/iMEcGR9nXHm9MApdM8gbl
tPxoa5Ze6qll9lNONCbe5wDwNVLS+Pf4v1qmBTM1uwsXHpzhQ1eBDlYxI6kymp/Y
cdH5S85GpJToxgXdNYF7Jy8=
-----END PRIVATE KEY-----
";
    const TEST_RSA_N: &str = "sI8quEHImG50A0GTkrC-osM8kzMAADUf0C6q1tSEG9nETRDfyfluOXMuSPCpKgP3dyGEr1O-1US8CsIrMM27uWFyPdu2zAM7ss7Q6Ei_qz-fjtTl4KE5nU47umsjg95GvkVX0lS_yepO-1iE6p09fHFWyCavIaiY21l3EEflL-eyFvH3BRoj73iah1A5_HuS-chCjmwsu8OwqfmVO03qTx5d5W4X53AOZ8dMdmAq7VIRsqKAiEnnG-Pc2ro6Au-_C4HfeMlrdiCcx-inEn0ZRtxFhh7eryF5KLEHKYx48ROwhHoQ8CrKZzM9q2JxEEH_NpXRVxfWP25amTdWDBTkrw";
    const TEST_RSA_E: &str = "AQAB";
    const TEST_ISS: &str = "https://auth.example.test";
    const TEST_AUD: &str = "test-aud";

    fn test_mldsa_keypair() -> (ml_dsa::SigningKey<MlDsa65>, JwkKey) {
        use ml_dsa::Keypair as _;
        let seed = ml_dsa::Seed::from([42u8; 32]);
        let sk = ml_dsa::SigningKey::<MlDsa65>::from_seed(&seed);
        let pub_b64 = URL_SAFE_NO_PAD.encode(sk.verifying_key().encode());
        let jwk = JwkKey {
            kty: "AKP".to_string(),
            key_use: Some("sig".to_string()),
            kid: Some("test-mldsa".to_string()),
            alg: Some(ML_DSA_65.to_string()),
            n: None,
            e: None,
            public_key: Some(pub_b64),
            private_key: None,
        };
        (sk, jwk)
    }

    fn test_rsa_jwk(key_use: Option<&str>) -> JwkKey {
        JwkKey {
            kty: "RSA".to_string(),
            key_use: key_use.map(str::to_string),
            kid: Some("test-rsa".to_string()),
            alg: Some("RS256".to_string()),
            n: Some(TEST_RSA_N.to_string()),
            e: Some(TEST_RSA_E.to_string()),
            public_key: None,
            private_key: None,
        }
    }

    async fn seeded_validator(jwks: Jwks, now: i64, clock_skew_secs: u64) -> TokenValidator {
        let validator = TokenValidator::new(TokenValidatorConfig {
            issuer_url: TEST_ISS.to_string(),
            audience: TEST_AUD.to_string(),
            clock_skew_secs,
            ..Default::default()
        })
        .with_clock(move || now);
        validator.jwks_cache.cache.write().await.insert(
            TEST_ISS.to_string(),
            CachedJwks {
                jwks,
                fetched_at: Utc::now(),
            },
        );
        validator
    }

    fn sign_mldsa_token(
        sk: &ml_dsa::SigningKey<MlDsa65>,
        header: &serde_json::Value,
        claims: &serde_json::Value,
    ) -> String {
        use ml_dsa::signature::Signer as _;
        let h = URL_SAFE_NO_PAD.encode(serde_json::to_vec(header).unwrap());
        let p = URL_SAFE_NO_PAD.encode(serde_json::to_vec(claims).unwrap());
        let signing_input = format!("{h}.{p}");
        let sig = sk.sign(signing_input.as_bytes());
        let s = URL_SAFE_NO_PAD.encode(sig.encode());
        format!("{h}.{p}.{s}")
    }

    fn sign_rs256_token(claims: &serde_json::Value) -> String {
        let mut header = Header::new(Algorithm::RS256);
        header.kid = Some("test-rsa".to_string());
        let key = EncodingKey::from_rsa_pem(TEST_RSA_KEY.as_bytes()).unwrap();
        encode(&header, claims, &key).unwrap()
    }

    fn base_claims(now: i64) -> serde_json::Value {
        serde_json::json!({
            "sub": "prn_1",
            "iss": TEST_ISS,
            "aud": TEST_AUD,
            "iat": now,
            "nbf": now,
            "exp": now + 3600,
            "type": "USER",
            "tier": "CLIENT",
            "name": "Test",
            "clients": [],
            "roles": [],
            "applications": [],
            "all_applications": false,
            "token_use": "api"
        })
    }

    #[test]
    fn find_key_rejects_non_sig_key_use_by_kid_and_fallback() {
        let validator = make_validator();

        for bad_use in ["enc", "other", ""] {
            let mut key = make_rsa_key("k-bad");
            key.key_use = Some(bad_use.to_string());
            let jwks = Jwks {
                keys: vec![key.clone()],
            };
            let err = validator.find_key(&jwks, Some("k-bad")).unwrap_err();
            assert!(
                matches!(err, AuthError::InvalidToken(_)),
                "{bad_use}: {err}"
            );
            let err = validator.find_key(&jwks, None).unwrap_err();
            assert!(
                matches!(err, AuthError::InvalidToken(_)),
                "{bad_use}: {err}"
            );
        }

        // Omitted `use` or `use: "sig"` are accepted.
        let mut no_use = make_rsa_key("k-none");
        no_use.key_use = None;
        let jwks = Jwks {
            keys: vec![no_use, make_rsa_key("k-sig")],
        };
        assert_eq!(
            validator
                .find_key(&jwks, Some("k-none"))
                .unwrap()
                .kid
                .as_deref(),
            Some("k-none")
        );
        assert_eq!(
            validator
                .find_key(&jwks, Some("k-sig"))
                .unwrap()
                .kid
                .as_deref(),
            Some("k-sig")
        );
    }

    #[tokio::test]
    async fn nbf_in_future_is_rejected_for_rs256_and_mldsa65() {
        let now = 1_800_000_000i64;
        let (kp, mldsa_jwk) = test_mldsa_keypair();
        let jwks = Jwks {
            keys: vec![test_rsa_jwk(Some("sig")), mldsa_jwk],
        };
        let validator = seeded_validator(jwks, now, 60).await;
        let mldsa_hdr = serde_json::json!({"alg": ML_DSA_65, "typ": "JWT", "kid": "test-mldsa"});

        // nbf beyond now + leeway (61s in future) -> rejected.
        let mut future_claims = base_claims(now);
        future_claims["nbf"] = serde_json::json!(now + 61);

        let err = validator
            .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &future_claims))
            .await
            .unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)), "mldsa: {err}");
        assert!(err.to_string().contains("nbf"), "mldsa: {err}");

        let err = validator
            .validate(&sign_rs256_token(&future_claims))
            .await
            .unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)), "rs256: {err}");
        assert!(err.to_string().contains("nbf"), "rs256: {err}");

        // nbf == now + leeway (60s in future) -> accepted.
        let mut edge_claims = base_claims(now);
        edge_claims["nbf"] = serde_json::json!(now + 60);
        assert!(
            validator
                .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &edge_claims))
                .await
                .is_ok()
        );
        assert!(
            validator
                .validate(&sign_rs256_token(&edge_claims))
                .await
                .is_ok()
        );
    }

    #[tokio::test]
    async fn token_use_allowlist_enforced_for_rs256_and_mldsa65() {
        let now = 1_800_000_000i64;
        let (kp, mldsa_jwk) = test_mldsa_keypair();
        let jwks = Jwks {
            keys: vec![test_rsa_jwk(Some("sig")), mldsa_jwk],
        };
        let validator = seeded_validator(jwks, now, 60).await;
        let mldsa_hdr = serde_json::json!({"alg": ML_DSA_65, "typ": "JWT", "kid": "test-mldsa"});

        for disallowed in ["field", "client_assertion", "portal", ""] {
            let mut claims = base_claims(now);
            claims["token_use"] = serde_json::json!(disallowed);

            let err = validator
                .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &claims))
                .await
                .unwrap_err();
            assert!(
                matches!(err, AuthError::InvalidToken(_)),
                "mldsa {disallowed:?}: {err}"
            );

            let err = validator
                .validate(&sign_rs256_token(&claims))
                .await
                .unwrap_err();
            assert!(
                matches!(err, AuthError::InvalidToken(_)),
                "rs256 {disallowed:?}: {err}"
            );
        }

        // Absent, "api", and "identity" are all accepted.
        for allowed in [None, Some("api"), Some("identity")] {
            let mut claims = base_claims(now);
            match allowed {
                Some(v) => claims["token_use"] = serde_json::json!(v),
                None => {
                    claims.as_object_mut().unwrap().remove("token_use");
                }
            }
            assert!(
                validator
                    .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &claims))
                    .await
                    .is_ok(),
                "mldsa {allowed:?}"
            );
            assert!(
                validator.validate(&sign_rs256_token(&claims)).await.is_ok(),
                "rs256 {allowed:?}"
            );
        }
    }

    #[tokio::test]
    async fn enc_use_jwk_rejected_in_rs256_and_mldsa65_validation() {
        let now = 1_800_000_000i64;
        let (kp, mut mldsa_jwk) = test_mldsa_keypair();
        mldsa_jwk.key_use = Some("enc".to_string());
        let jwks = Jwks {
            keys: vec![test_rsa_jwk(Some("enc")), mldsa_jwk],
        };
        let validator = seeded_validator(jwks, now, 60).await;
        let claims = base_claims(now);
        let mldsa_hdr = serde_json::json!({"alg": ML_DSA_65, "typ": "JWT", "kid": "test-mldsa"});

        let err = validator
            .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &claims))
            .await
            .unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)), "mldsa: {err}");

        let err = validator
            .validate(&sign_rs256_token(&claims))
            .await
            .unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)), "rs256: {err}");
    }

    #[tokio::test]
    async fn crit_header_rejected_in_mldsa65() {
        let now = 1_800_000_000i64;
        let (kp, mldsa_jwk) = test_mldsa_keypair();
        let jwks = Jwks {
            keys: vec![mldsa_jwk],
        };
        let validator = seeded_validator(jwks, now, 60).await;
        let claims = base_claims(now);

        for crit in [serde_json::json!(["b64"]), serde_json::json!([])] {
            let hdr = serde_json::json!({
                "alg": ML_DSA_65,
                "typ": "JWT",
                "kid": "test-mldsa",
                "crit": crit
            });
            let tok = sign_mldsa_token(&kp, &hdr, &claims);
            let err = validator.validate(&tok).await.unwrap_err();
            assert!(matches!(err, AuthError::InvalidToken(_)), "{err}");
            assert!(err.to_string().contains("crit"), "{err}");
        }
    }

    #[tokio::test]
    async fn exact_now_eq_exp_is_expired() {
        let now = 1_800_000_000i64;
        let (kp, mldsa_jwk) = test_mldsa_keypair();
        let jwks = Jwks {
            keys: vec![test_rsa_jwk(Some("sig")), mldsa_jwk],
        };
        let validator = seeded_validator(jwks, now, 0).await;
        let mldsa_hdr = serde_json::json!({"alg": ML_DSA_65, "typ": "JWT", "kid": "test-mldsa"});

        // Exact boundary: now == exp (leeway 0) -> TokenExpired (RFC 7519 §4.1.4).
        let mut at_exp = base_claims(now);
        at_exp["exp"] = serde_json::json!(now);
        assert!(matches!(
            validator
                .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &at_exp))
                .await,
            Err(AuthError::TokenExpired)
        ));
        assert!(matches!(
            validator.validate(&sign_rs256_token(&at_exp)).await,
            Err(AuthError::TokenExpired)
        ));

        // 1 second before exp -> valid.
        let mut before_exp = base_claims(now);
        before_exp["exp"] = serde_json::json!(now + 1);
        assert!(
            validator
                .validate(&sign_mldsa_token(&kp, &mldsa_hdr, &before_exp))
                .await
                .is_ok()
        );
        assert!(
            validator
                .validate(&sign_rs256_token(&before_exp))
                .await
                .is_ok()
        );

        // With leeway=60: now - 60 == exp -> TokenExpired; now - 59 == exp -> valid.
        let validator_skew = seeded_validator(
            Jwks {
                keys: vec![test_rsa_jwk(Some("sig")), test_mldsa_keypair().1],
            },
            now,
            60,
        )
        .await;
        assert!(matches!(
            validator_skew.check_exp(now - 60),
            Err(AuthError::TokenExpired)
        ));
        assert!(validator_skew.check_exp(now - 59).is_ok());
    }

    // ─── HmacTokenValidator ─────────────────────────────────────────────

    fn make_hs256_token(sub: &str, iss: &str, aud: &str, secret: &str) -> String {
        let now = chrono::Utc::now().timestamp();
        let claims = AccessTokenClaims {
            sub: sub.to_string(),
            iss: iss.to_string(),
            aud: aud.to_string(),
            exp: now + 3600,
            iat: now,
            nbf: now,
            jti: "jti_test".to_string(),
            principal_type: "USER".to_string(),
            tier: "ANCHOR".to_string(),
            scope: String::new(),
            email: Some("test@example.com".to_string()),
            name: "Test".to_string(),
            clients: vec!["*".to_string()],
            roles: vec!["admin".to_string()],
            applications: vec![],
            all_applications: false,
            token_use: None,
            azp: None,
        };

        let header = Header::new(Algorithm::HS256);
        encode(
            &header,
            &claims,
            &EncodingKey::from_secret(secret.as_bytes()),
        )
        .unwrap()
    }

    #[test]
    fn hmac_validator_accepts_valid_token() {
        let secret = "my-test-secret-at-least-32-chars!";
        let token = make_hs256_token("prn_1", "fc", "fc", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let ctx = validator.validate(&token).unwrap();
        assert_eq!(ctx.principal_id(), "prn_1");
        assert!(ctx.is_anchor());
        assert!(ctx.has_role("admin"));
        assert_eq!(ctx.email(), Some("test@example.com"));
    }

    #[test]
    fn hmac_validator_rejects_wrong_secret() {
        let token = make_hs256_token("prn_1", "fc", "fc", "secret-a");
        let validator = HmacTokenValidator::new("secret-b", "fc", "fc");

        let err = validator.validate(&token).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn hmac_validator_rejects_wrong_issuer() {
        let secret = "shared-secret-for-testing-12345!";
        let token = make_hs256_token("prn_1", "wrong-issuer", "fc", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let err = validator.validate(&token).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn hmac_validator_rejects_wrong_audience() {
        let secret = "shared-secret-for-testing-12345!";
        let token = make_hs256_token("prn_1", "fc", "wrong-aud", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let err = validator.validate(&token).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn hmac_validator_rejects_expired_token() {
        let secret = "shared-secret-for-testing-12345!";
        let now = chrono::Utc::now().timestamp();
        let claims = AccessTokenClaims {
            sub: "prn_1".to_string(),
            iss: "fc".to_string(),
            aud: "fc".to_string(),
            exp: now - 100, // expired
            iat: now - 200,
            nbf: now - 200,
            jti: "j".to_string(),
            principal_type: "USER".to_string(),
            tier: "CLIENT".to_string(),
            scope: String::new(),
            email: None,
            name: "t".to_string(),
            clients: vec![],
            roles: vec![],
            applications: vec![],
            all_applications: false,
            token_use: None,
            azp: None,
        };
        let token = encode(
            &Header::new(Algorithm::HS256),
            &claims,
            &EncodingKey::from_secret(secret.as_bytes()),
        )
        .unwrap();

        let validator = HmacTokenValidator::new(secret, "fc", "fc");
        let err = validator.validate(&token).unwrap_err();
        assert!(matches!(err, AuthError::TokenExpired));
    }

    #[test]
    fn hmac_validator_validate_bearer_strips_prefix() {
        let secret = "shared-secret-for-testing-12345!";
        let token = make_hs256_token("prn_1", "fc", "fc", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let ctx = validator
            .validate_bearer(&format!("Bearer {}", token))
            .unwrap();
        assert_eq!(ctx.principal_id(), "prn_1");
    }

    #[test]
    fn hmac_validator_validate_bearer_rejects_missing_prefix() {
        let secret = "shared-secret-for-testing-12345!";
        let token = make_hs256_token("prn_1", "fc", "fc", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let err = validator.validate_bearer(&token).unwrap_err();
        assert!(matches!(err, AuthError::InvalidToken(_)));
    }

    #[test]
    fn hmac_validator_returns_bearer_token_in_context() {
        let secret = "shared-secret-for-testing-12345!";
        let token = make_hs256_token("prn_1", "fc", "fc", secret);
        let validator = HmacTokenValidator::new(secret, "fc", "fc");

        let ctx = validator.validate(&token).unwrap();
        assert_eq!(ctx.bearer_token(), token);
    }
}
