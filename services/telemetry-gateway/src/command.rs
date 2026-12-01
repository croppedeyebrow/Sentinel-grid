//! Orders the gateway carries, and what it reports about them.
//!
//! The gateway is not the authority here. It reads orders the Mission API has
//! approved, attaches them to the answer a unit was getting anyway, and
//! reports on the stream what became of them. Command state is written in one
//! place only, which is the same rule telemetry follows: one writer per kind
//! of state.

use std::time::Duration;

use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use tokio::time::timeout;
use tokio_postgres::NoTls;

/// How long a read of pending orders may take.
///
/// It sits on the path that answers a frame, so it is bounded: a unit waiting
/// for its receipt must not wait on a slow query, and a frame answered without
/// an order is correct — the order rides out on the next one.
const READ_TIMEOUT: Duration = Duration::from_millis(500);

/// An order as it travels to a unit.
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct PendingCommand {
    /// Identifies the order. A unit answers by this id, so a repeat after a
    /// lost answer is recognisably the same instruction.
    pub command_id: String,
    /// What the unit is being told to do.
    pub kind: String,
    /// After this the order is not worth doing, and the unit discards it
    /// rather than executing a stale instruction.
    pub valid_until: DateTime<Utc>,
}

/// What a unit says about an order, carried on its next frame.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct CommandAck {
    /// The order being answered.
    pub command_id: String,
    /// What the unit made of it.
    pub outcome: AckOutcome,
    /// What the unit says about a failure, for the receipt log.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub detail: Option<String>,
}

/// What a unit answers with.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum AckOutcome {
    /// The unit has the order and will carry it out.
    Accepted,
    /// It is done.
    Completed,
    /// It could not be carried out.
    Failed,
    /// It arrived too late to be worth doing. Not a failure of the unit:
    /// nothing was asked of it in time.
    Discarded,
}

/// What the gateway reports to the platform about an order.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CommandRecord {
    /// The order.
    pub command_id: String,
    /// What happened to it.
    pub event: String,
    /// Any detail the unit gave.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub detail: Option<String>,
}

impl CommandRecord {
    /// The order went out on a receipt.
    #[must_use]
    pub fn dispatched(command_id: String) -> Self {
        Self {
            command_id,
            event: "dispatched".to_owned(),
            detail: None,
        }
    }

    /// The unit answered.
    #[must_use]
    pub fn answered(ack: &CommandAck) -> Self {
        let event = match ack.outcome {
            AckOutcome::Accepted => "acknowledged",
            AckOutcome::Completed => "completed",
            AckOutcome::Failed => "failed",
            AckOutcome::Discarded => "discarded",
        };
        Self {
            command_id: ack.command_id.clone(),
            event: event.to_owned(),
            detail: ack.detail.clone(),
        }
    }
}

/// Reads approved orders for a unit, read-only.
///
/// The gateway holds no write credential for command state, exactly as it
/// holds none for telemetry: it reads what to carry and reports what it did.
#[derive(Clone)]
pub struct CommandSource {
    dsn: String,
}

impl CommandSource {
    /// Builds a source from a connection string.
    #[must_use]
    pub fn new(dsn: String) -> Self {
        Self { dsn }
    }

    /// The order a unit should be given now, if any.
    ///
    /// An order past its moment is never handed out, and the newest approved
    /// order wins: there is at most one unfinished order per unit, which the
    /// platform's schema enforces.
    pub async fn pending(&self, unit_id: &str, now: DateTime<Utc>) -> Option<PendingCommand> {
        match timeout(READ_TIMEOUT, self.query(unit_id, now)).await {
            Ok(Ok(command)) => command,
            // A frame answered without an order is correct: the order rides
            // out on the next frame, and refusing the frame would lose
            // telemetry over an order that can wait.
            Ok(Err(error)) => {
                tracing::warn!(%error, unit = unit_id, "cannot read pending commands");
                None
            }
            Err(_) => {
                tracing::warn!(unit = unit_id, "reading pending commands timed out");
                None
            }
        }
    }

    async fn query(
        &self,
        unit_id: &str,
        now: DateTime<Utc>,
    ) -> Result<Option<PendingCommand>, tokio_postgres::Error> {
        let (client, connection) = tokio_postgres::connect(&self.dsn, NoTls).await?;
        let worker = tokio::spawn(async move {
            if let Err(error) = connection.await {
                tracing::warn!(%error, "command source connection closed");
            }
        });

        let rows = client
            .query(
                "SELECT id::text, kind, valid_until
                 FROM patrol_commands
                 WHERE patrol_unit_id = $1::text::uuid
                   AND status IN ('APPROVED', 'DISPATCHED')
                   AND valid_until > $2::timestamptz
                 ORDER BY requested_at DESC
                 LIMIT 1",
                &[&unit_id, &now],
            )
            .await;

        worker.abort();
        let rows = rows?;

        Ok(rows.first().map(|row| PendingCommand {
            command_id: row.get(0),
            kind: row.get(1),
            valid_until: row.get(2),
        }))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_answer_becomes_the_event_the_platform_applies() {
        let accepted = CommandAck {
            command_id: "cmd-1".to_owned(),
            outcome: AckOutcome::Accepted,
            detail: None,
        };
        assert_eq!(CommandRecord::answered(&accepted).event, "acknowledged");

        let discarded = CommandAck {
            command_id: "cmd-1".to_owned(),
            outcome: AckOutcome::Discarded,
            detail: Some("expired before arrival".to_owned()),
        };
        let record = CommandRecord::answered(&discarded);
        // A stale order the unit refused to execute is reported as discarded,
        // which is not a failure of the unit.
        assert_eq!(record.event, "discarded");
        assert_eq!(record.detail.as_deref(), Some("expired before arrival"));
    }

    #[test]
    fn a_dispatch_is_reported_without_a_unit_detail() {
        let record = CommandRecord::dispatched("cmd-2".to_owned());

        assert_eq!(record.event, "dispatched");
        assert!(record.detail.is_none());
    }

    #[test]
    fn an_ack_is_read_from_the_published_shape() {
        let ack: CommandAck =
            serde_json::from_str(r#"{"commandId":"cmd-3","outcome":"completed"}"#).expect("decode");

        assert_eq!(ack.command_id, "cmd-3");
        assert_eq!(ack.outcome, AckOutcome::Completed);
    }

    #[test]
    fn an_ack_with_an_undeclared_field_is_refused() {
        // A field the gateway does not know may be the sender's whole intent,
        // so the frame is refused rather than half-read.
        let decoded: Result<CommandAck, _> =
            serde_json::from_str(r#"{"commandId":"cmd-3","outcome":"completed","force":true}"#);

        assert!(decoded.is_err());
    }
}
