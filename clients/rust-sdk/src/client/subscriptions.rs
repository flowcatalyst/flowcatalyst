//! Subscription management operations.

use super::applications::CreatedResponse;
use super::{ClientError, FlowCatalystClient};
use crate::client::SyncResult;
use crate::client::seg;
use serde::{Deserialize, Serialize};

/// Paginated list of subscriptions — `GET /api/subscriptions`.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SubscriptionListResponse {
    pub subscriptions: Vec<SubscriptionResponse>,
    #[serde(default)]
    pub total: u64,
}

/// Custom config entry returned on subscription responses.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ConfigEntry {
    pub key: String,
    pub value: String,
}

/// Request to create a subscription.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase")]
pub struct CreateSubscriptionRequest {
    /// Unique code for this subscription
    pub code: String,
    /// Human-readable name
    pub name: String,
    /// Optional description
    #[serde(skip_serializing_if = "Option::is_none")]
    pub description: Option<String>,
    /// Webhook endpoint URL
    pub endpoint: String,
    /// Connection ID (references msg_connections, optional)
    #[serde(skip_serializing_if = "Option::is_none")]
    pub connection_id: Option<String>,
    /// Event type bindings (patterns with optional filters)
    #[serde(default)]
    pub event_types: Vec<EventTypeBinding>,
    /// Client ID for multi-tenant scoping
    #[serde(skip_serializing_if = "Option::is_none")]
    pub client_id: Option<String>,
    /// Dispatch pool ID for rate limiting
    #[serde(skip_serializing_if = "Option::is_none")]
    pub dispatch_pool_id: Option<String>,
    /// Service account ID for authentication
    #[serde(skip_serializing_if = "Option::is_none")]
    pub service_account_id: Option<String>,
    /// Dispatch mode
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mode: Option<String>,
    /// Webhook timeout in seconds
    #[serde(skip_serializing_if = "Option::is_none")]
    pub timeout_seconds: Option<u32>,
    /// Maximum retry attempts
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_retries: Option<u32>,
    /// Send raw data only (no envelope)
    #[serde(default)]
    pub data_only: bool,
}

/// Event type binding with wildcard pattern support.
///
/// Supports patterns like `"orders:*:*:*"` to match all events from the orders app.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct EventTypeBinding {
    /// Event type code or pattern (supports `*` wildcard per segment)
    pub event_type_code: String,
    /// Optional filter expression
    #[serde(skip_serializing_if = "Option::is_none")]
    pub filter: Option<String>,
}

/// Request to update a subscription.
#[derive(Debug, Clone, Serialize, Deserialize, Default)]
#[serde(rename_all = "camelCase")]
pub struct UpdateSubscriptionRequest {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub name: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub description: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub endpoint: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub connection_id: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub timeout_seconds: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_retries: Option<u32>,
}

/// Subscription response from the platform API.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SubscriptionResponse {
    pub id: String,
    pub code: String,
    pub name: String,
    #[serde(default)]
    pub description: Option<String>,
    #[serde(default)]
    pub client_id: Option<String>,
    #[serde(default)]
    pub client_identifier: Option<String>,
    #[serde(default)]
    pub event_types: Vec<EventTypeBinding>,
    pub endpoint: String,
    #[serde(default)]
    pub connection_id: Option<String>,
    #[serde(default)]
    pub queue: Option<String>,
    #[serde(default)]
    pub source: Option<String>,
    /// `ACTIVE`, `PAUSED` (jobs are created and held) or `DISABLED` (no jobs
    /// are created).
    pub status: String,
    #[serde(default)]
    pub max_age_seconds: u32,
    #[serde(default)]
    pub dispatch_pool_id: Option<String>,
    #[serde(default)]
    pub dispatch_pool_code: Option<String>,
    #[serde(default)]
    pub delay_seconds: u32,
    #[serde(default)]
    pub sequence: i32,
    pub mode: String,
    #[serde(default)]
    pub timeout_seconds: u32,
    #[serde(default)]
    pub max_retries: u32,
    #[serde(default)]
    pub service_account_id: Option<String>,
    #[serde(default)]
    pub data_only: bool,
    #[serde(default)]
    pub application_code: Option<String>,
    #[serde(default)]
    pub client_scoped: bool,
    /// Per-subscription custom configuration entries (key/value pairs).
    /// Returned by the platform as part of every subscription response.
    #[serde(default)]
    pub custom_config: Vec<ConfigEntry>,
    pub created_at: String,
    pub updated_at: String,
}

/// Request body for the per-resource sync endpoint.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncSubscriptionsRequest {
    /// Scope the sync to one client (`clientId` in the body). Absent syncs
    /// the application's global subscriptions.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub client_id: Option<String>,
    pub subscriptions: Vec<SyncSubscriptionItem>,
}

/// A subscription item for sync — matches platform's SyncSubscriptionInput.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncSubscriptionItem {
    pub code: String,
    pub name: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub description: Option<String>,
    /// Delivery URL. Always required: an absolute `http(s)` URL.
    pub target: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub connection_id: Option<String>,
    /// Connection code, stable across environments. Resolves a connection
    /// owned by this application unless `shared_connection` is set.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub connection_code: Option<String>,
    /// Resolve `connection_code` among the shared (application-less)
    /// connections. Requires `connection_code`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub shared_connection: Option<bool>,
    pub event_types: Vec<SyncEventTypeBinding>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub dispatch_pool_code: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub mode: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub max_retries: Option<u32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub timeout_seconds: Option<u32>,
    #[serde(default)]
    pub data_only: bool,
}

/// Event type binding for subscription sync.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct SyncEventTypeBinding {
    pub event_type_code: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub filter: Option<String>,
}

/// Subscriptions resource accessor — created via [`FlowCatalystClient::subscriptions`].
#[derive(Debug, Clone, Copy)]
pub struct Subscriptions<'a> {
    pub(crate) client: &'a FlowCatalystClient,
}

impl Subscriptions<'_> {
    /// Create a new subscription.
    ///
    /// Returns `{ id }` only. Call `get(&id)` if you need the full record.
    pub async fn create(
        &self,
        req: &CreateSubscriptionRequest,
    ) -> Result<CreatedResponse, ClientError> {
        self.client.post("/api/subscriptions", req).await
    }

    /// Get a subscription by ID.
    pub async fn get(&self, id: &str) -> Result<SubscriptionResponse, ClientError> {
        self.client
            .get(&format!("/api/subscriptions/{}", seg(id)))
            .await
    }

    /// List subscriptions with optional filters.
    pub async fn list(
        &self,
        client_id: Option<&str>,
        status: Option<&str>,
    ) -> Result<SubscriptionListResponse, ClientError> {
        let mut params = Vec::new();
        if let Some(s) = status {
            params.push(("status", s.to_string()));
        }
        if let Some(cid) = client_id {
            params.push(("clientId", cid.to_string()));
        }
        let query = FlowCatalystClient::query_string(&params);
        self.client
            .get(&format!("/api/subscriptions{}", query))
            .await
    }

    /// Update a subscription (204). Call `get(id)` for the updated record.
    pub async fn update(
        &self,
        id: &str,
        req: &UpdateSubscriptionRequest,
    ) -> Result<(), ClientError> {
        self.client
            .put_empty(&format!("/api/subscriptions/{}", seg(id)), req)
            .await
    }

    /// Pause (hold) a subscription: dispatch jobs are still created for its
    /// events and wait, pending, until [`resume`](Self::resume). To stop
    /// creating jobs at all, use [`disable`](Self::disable).
    pub async fn pause(&self, id: &str) -> Result<(), ClientError> {
        self.client
            .post_empty(&format!("/api/subscriptions/{}/pause", seg(id)))
            .await
    }

    /// Resume a paused (held) subscription: `PAUSED` to `ACTIVE`, releasing
    /// its held jobs. The platform refuses a `DISABLED` subscription with 409
    /// `SUBSCRIPTION_DISABLED` (use [`enable`](Self::enable)).
    pub async fn resume(&self, id: &str) -> Result<(), ClientError> {
        self.client
            .post_empty(&format!("/api/subscriptions/{}/resume", seg(id)))
            .await
    }

    /// Disable (turn off) a subscription: no dispatch jobs are created until
    /// [`enable`](Self::enable). Events stay available for replay after
    /// enabling.
    pub async fn disable(&self, id: &str) -> Result<(), ClientError> {
        self.client
            .post_empty(&format!("/api/subscriptions/{}/disable", seg(id)))
            .await
    }

    /// Enable a disabled subscription: `DISABLED` to `ACTIVE`. The platform
    /// refuses a `PAUSED` subscription with 409 `SUBSCRIPTION_PAUSED` (use
    /// [`resume`](Self::resume)).
    pub async fn enable(&self, id: &str) -> Result<(), ClientError> {
        self.client
            .post_empty(&format!("/api/subscriptions/{}/enable", seg(id)))
            .await
    }

    /// Delete a subscription.
    pub async fn delete(&self, id: &str) -> Result<(), ClientError> {
        self.client
            .delete_req(&format!("/api/subscriptions/{}", seg(id)))
            .await
    }

    /// Sync subscriptions for an application — declarative reconciliation
    /// against `POST /api/applications/{appCode}/subscriptions/sync`.
    pub async fn sync(
        &self,
        app_code: &str,
        req: &SyncSubscriptionsRequest,
        remove_unlisted: bool,
    ) -> Result<SyncResult, ClientError> {
        let query = if remove_unlisted {
            "?removeUnlisted=true"
        } else {
            ""
        };
        // Repeatable: the platform applies a sync as one idempotent batch
        // (`internal/platform/sdksync`), so a repeat leaves the same state;
        // its answer counts the second pass.
        self.client
            .post_repeatable(
                &format!(
                    "/api/applications/{}/subscriptions/sync{}",
                    seg(app_code),
                    query
                ),
                req,
            )
            .await
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn sync_item_carries_connection_code_and_client_id() {
        use crate::client::test_support::MockPlatform;
        let stub = MockPlatform::start(&[(
            "POST",
            "/api/applications/orders/subscriptions/sync",
            200,
            r#"{"applicationCode":"orders","created":1,"updated":0,"deleted":0,"syncedCodes":["a"]}"#,
        )])
        .await;
        let req = SyncSubscriptionsRequest {
            client_id: Some("clt_1".into()),
            subscriptions: vec![SyncSubscriptionItem {
                code: "a".into(),
                name: "A".into(),
                description: None,
                target: "https://x.example/hook".into(),
                connection_id: None,
                connection_code: Some("billing".into()),
                shared_connection: Some(true),
                event_types: vec![],
                dispatch_pool_code: None,
                mode: None,
                max_retries: None,
                timeout_seconds: None,
                data_only: false,
            }],
        };
        stub.client()
            .subscriptions()
            .sync("orders", &req, false)
            .await
            .unwrap();
        let body = stub.single().json();
        assert_eq!(body["clientId"], "clt_1");
        assert_eq!(body["subscriptions"][0]["connectionCode"], "billing");
        assert_eq!(body["subscriptions"][0]["sharedConnection"], true);
        assert!(body["subscriptions"][0].get("connectionId").is_none());
    }

    /// `source` is a plain `Option<String>`, not a closed enum — a
    /// `FUNCTION`-sourced subscription (function promotion) must deserialize
    /// the same as any other source value.
    #[test]
    fn deserializes_function_source() {
        let json = r#"{
            "id": "sub_1",
            "code": "orders-shipped",
            "name": "Orders Shipped",
            "endpoint": "https://example.com/webhook",
            "source": "FUNCTION",
            "status": "ACTIVE",
            "mode": "IMMEDIATE",
            "createdAt": "2026-01-01T00:00:00Z",
            "updatedAt": "2026-01-01T00:00:00Z"
        }"#;

        let sub: SubscriptionResponse = serde_json::from_str(json).unwrap();
        assert_eq!(sub.source.as_deref(), Some("FUNCTION"));
    }

    #[tokio::test]
    async fn create_reads_the_id_update_accepts_204_and_list_sends_client_id() {
        use crate::client::test_support::MockPlatform;
        let stub = MockPlatform::start(&[
            ("POST", "/api/subscriptions", 201, r#"{"id":"sub_1"}"#),
            ("PUT", "/api/subscriptions/sub_1", 204, ""),
            (
                "GET",
                "/api/subscriptions",
                200,
                r#"{"subscriptions":[],"total":0}"#,
            ),
        ])
        .await;
        let c = stub.client();
        let created = c
            .subscriptions()
            .create(&CreateSubscriptionRequest {
                code: "ship".into(),
                name: "Ship".into(),
                endpoint: "https://example.com/hook".into(),
                ..Default::default()
            })
            .await
            .unwrap();
        assert_eq!(created.id, "sub_1");
        c.subscriptions()
            .update(
                "sub_1",
                &UpdateSubscriptionRequest {
                    max_retries: Some(3),
                    ..Default::default()
                },
            )
            .await
            .unwrap();
        c.subscriptions()
            .list(Some("clt_1"), Some("ACTIVE"))
            .await
            .unwrap();
        let reqs = stub.requests();
        assert_eq!(reqs[1].json(), serde_json::json!({"maxRetries": 3}));
        assert_eq!(
            reqs[2].query_pairs(),
            vec![
                ("status".to_string(), "ACTIVE".to_string()),
                ("clientId".to_string(), "clt_1".to_string())
            ]
        );
    }

    #[tokio::test]
    async fn pause_resume_disable_and_enable_post_their_routes() {
        use crate::client::test_support::MockPlatform;
        let stub = MockPlatform::start(&[
            ("POST", "/api/subscriptions/sub_1/pause", 204, ""),
            ("POST", "/api/subscriptions/sub_1/resume", 204, ""),
            ("POST", "/api/subscriptions/sub_1/disable", 204, ""),
            ("POST", "/api/subscriptions/sub_1/enable", 204, ""),
        ])
        .await;
        let c = stub.client();
        let subs = c.subscriptions();
        subs.pause("sub_1").await.unwrap();
        subs.resume("sub_1").await.unwrap();
        subs.disable("sub_1").await.unwrap();
        subs.enable("sub_1").await.unwrap();
        let reqs = stub.requests();
        let seen: Vec<(&str, &str)> = reqs
            .iter()
            .map(|r| (r.method.as_str(), r.path.as_str()))
            .collect();
        assert_eq!(
            seen,
            vec![
                ("POST", "/api/subscriptions/sub_1/pause"),
                ("POST", "/api/subscriptions/sub_1/resume"),
                ("POST", "/api/subscriptions/sub_1/disable"),
                ("POST", "/api/subscriptions/sub_1/enable"),
            ]
        );
    }
}
