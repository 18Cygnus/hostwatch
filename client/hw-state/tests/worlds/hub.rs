use std::collections::{BTreeMap, BTreeSet};

use serde_json::{Value, json};

pub const START: i64 = 1_798_880_400_000;

pub fn stamp(ms: i64) -> String {
    jiff::Timestamp::from_millisecond(ms).unwrap().to_string()
}

#[derive(Clone)]
pub struct Server {
    pub rev: u64,
    pub name: String,
    pub status: &'static str,
    pub online: bool,
    pub sampled: i64,
    pub offline_since: Option<i64>,
}

#[derive(Clone)]
pub struct Alert {
    pub status: &'static str,
    pub count: i64,
    pub since: i64,
    pub urgency: &'static str,
}

pub struct Hub {
    pub now: i64,
    pub clock_off: i64,
    pub up: bool,
    pub refuses: bool,
    pub revoked: bool,
    pub failing: Option<&'static str>,
    pub servers: BTreeMap<String, Server>,
    pub alerts: BTreeMap<String, Alert>,
    pub ever: Vec<String>,
    pub results: BTreeMap<String, Option<u64>>,
    pub clocks_back: BTreeSet<String>,
    pub mark: u64,
    pub muted: u64,
    pub grouped: bool,
    pub silent_until: i64,
    pub window_until: Option<i64>,
    pub quiet: Option<[&'static str; 2]>,
    pub role: &'static str,
    pub offline: bool,
    pub page: usize,
    pub version: &'static str,
    made: u64,
    log: Vec<(u64, i64, String)>,
    floor: u64,
    pub last: u64,
}

fn frame(id: u64, name: &str, data: &Value) -> String {
    format!("id: {id}\nevent: {name}\ndata: {data}\n\n")
}

impl Hub {
    pub fn new() -> Self {
        let mut hub = Self {
            now: START,
            clock_off: 0,
            up: true,
            refuses: false,
            revoked: false,
            failing: None,
            servers: BTreeMap::new(),
            alerts: BTreeMap::new(),
            ever: vec![],
            results: BTreeMap::new(),
            clocks_back: BTreeSet::new(),
            mark: 0,
            muted: 0,
            grouped: false,
            silent_until: START,
            window_until: None,
            quiet: None,
            role: "admin",
            offline: false,
            page: 2,
            version: "0.1.2",
            made: 0,
            log: vec![],
            floor: 1_000,
            last: 1_000,
        };
        for _ in 0..3 {
            hub.create();
        }
        hub.open_alert();
        hub.open_alert();
        hub
    }

    pub fn publish(&mut self, name: &str, data: Value) {
        self.last += 1;
        self.log
            .push((self.last, self.now, frame(self.last, name, &data)));
        while self.log.len() > 30
            || self
                .log
                .first()
                .is_some_and(|first| self.now - first.1 > 120_000)
        {
            self.floor = self.log.remove(0).0;
        }
    }

    pub fn restart(&mut self, forward: bool) {
        self.last = if forward {
            self.last + 1_000_000
        } else {
            self.last / 2
        };
        self.floor = self.last;
        self.log.clear();
    }

    pub fn forget(&mut self) {
        self.floor = self.last;
        self.log.clear();
    }

    pub fn greet(&self, seen: Option<u64>) -> (String, u64) {
        let hello =
            json!({ "server_time": stamp(self.now + self.clock_off), "keepalive_seconds": 15 });
        let known = seen.filter(|seen| (self.floor..=self.last).contains(seen));
        let text = "retry: 1000\n\n".to_string();
        match (seen, known) {
            (None, _) => (text + &frame(self.last, "hello", &hello), self.last),
            (_, Some(seen)) => (text + &frame(seen, "hello", &hello), seen),
            _ => {
                let resync = frame(
                    self.last,
                    "resync",
                    &json!({ "reason": "replay_unavailable" }),
                );
                (text + &frame(0, "hello", &hello) + &resync, self.last)
            }
        }
    }

    pub fn after(&self, cursor: u64) -> Vec<(u64, String)> {
        let new = self.log.iter().filter(|(id, ..)| *id > cursor);
        new.map(|(id, _, text)| (*id, text.clone())).collect()
    }

    pub fn create(&mut self) {
        self.made += 1;
        let id = format!("hst_{:03}", self.made);
        let server = Server {
            rev: 1,
            name: id.clone(),
            status: "ok",
            online: true,
            sampled: self.now,
            offline_since: None,
        };
        self.servers.insert(id.clone(), server);
        self.ever.push(id.clone());
        self.publish(
            "host.created",
            json!({ "host_id": id, "name": id, "status": "ok" }),
        );
    }

    pub fn delete(&mut self, id: &str) {
        self.servers.remove(id);
        self.publish("host.deleted", json!({ "host_id": id }));
    }

    pub fn update(
        &mut self,
        id: &str,
        edited: bool,
        clock_back: bool,
        change: impl FnOnce(&mut Server),
    ) {
        let now = self.now;
        let server = self.servers.get_mut(id).unwrap();
        change(server);
        server.rev += 1;
        server.offline_since = if server.online {
            None
        } else {
            server.offline_since.or(Some(now))
        };
        if clock_back {
            self.clocks_back.insert(id.into());
        }
        server.sampled = if clock_back {
            server.sampled - 300_000
        } else {
            now.max(server.sampled + 1)
        };
        let mut event = json!({
            "host_id": id, "status": server.status, "status_reason": format!("r{}", server.rev),
            "presence_state": if server.online { "online" } else { "offline" }, "latest": latest(server),
        });
        if edited {
            event["edited"] = true.into();
        }
        self.publish("host.updated", event);
    }

    pub fn open_alert(&mut self) {
        self.made += 1;
        let id = format!("inc_{:03}", self.made);
        self.alerts.insert(
            id.clone(),
            Alert {
                status: "open",
                count: 0,
                since: self.now + self.clock_off,
                urgency: "wake",
            },
        );
        self.tell_alert(&id, "opened");
    }

    pub fn tell_alert(&mut self, id: &str, change: &str) {
        let status = self.alerts[id].status;
        let data = json!({ "incident_id": id, "change": change, "status": status, "severity": "crit", "host_id": null, "check_id": null });
        self.publish("incident.changed", data);
    }

    pub fn move_alert(&mut self, id: &str, status: &'static str) -> bool {
        let now = self.now + self.clock_off;
        let Some(alert) = self.alerts.get_mut(id) else {
            return false;
        };
        if alert.status == "resolved" {
            alert.since = now;
        }
        alert.status = status;
        let change = match status {
            "ack" => "acknowledged",
            "open" => "reopened",
            _ => "resolved",
        };
        self.tell_alert(id, change);
        true
    }

    fn alert(&self, id: &str) -> Value {
        let alert = &self.alerts[id];
        json!({
            "id": id, "rule": { "id": "rul_1", "name": "Disk", "kind": "host_rebooted" }, "urgency": alert.urgency, "severity": "crit",
            "status": alert.status, "subject_type": "hub", "title": id, "lede": "l", "in_maintenance": false,
            "opened_at": stamp(START), "reopened_at": stamp(alert.since), "suppressed_count": 0, "notify_count": alert.count,
        })
    }

    pub fn answer(&self, path: &str) -> (u16, String) {
        let refused = |status: u16, code: &str| {
            (
                status,
                json!({ "code": code, "request_id": "req_TEST", "title": code, "status": status })
                    .to_string(),
            )
        };
        if self.refuses || self.revoked {
            return refused(401, "unauthenticated");
        }
        if self.failing.is_some_and(|part| path.contains(part)) {
            return refused(500, "internal");
        }
        let (path, query) = path.split_once('?').unwrap_or((path, ""));
        let query: BTreeMap<&str, &str> = query
            .split('&')
            .filter_map(|one| one.split_once('='))
            .collect();
        let page = |rows: Vec<(String, Value)>| {
            let after = query.get("cursor").copied().unwrap_or("");
            let mut left = rows.into_iter().filter(|(id, _)| id.as_str() > after);
            let items: Vec<_> = left.by_ref().take(self.page).collect();
            let next = left.next().and(items.last()).map(|(id, _)| id.clone());
            json!({ "items": items.into_iter().map(|(_, row)| row).collect::<Vec<_>>(), "next_cursor": next })
        };
        let body = match path.strip_prefix("/api/v1").unwrap() {
            "/me" => json!({
                "user": { "id": "usr_1", "email": "a@example.test", "display_name": "Ada", "role": self.role, "created_via": "cli", "created_at": stamp(START) },
                "permissions": { "role": self.role, "can_write": true },
            }),
            "/hub/status" => json!({
                "now": stamp(self.now + self.clock_off), "version": self.version, "started_at": stamp(START), "uptime_seconds": 1, "public_url": "x", "https": true,
                "offline_since": self.offline.then(|| stamp(START)),
                "secrets": { "state": "ok", "needs_reentry": [] }, "heartbeat": { "configured": false }, "backup": { "stale": false, "stale_after_hours": 36 },
                "storage": {}, "counts": { "hosts": self.servers.len(), "checks": 0, "rules_enabled": 0 }, "latest_agent_version": "0.1.2",
                "onboarding": { "host_added": true, "channel_tested": true, "heartbeat_configured": true, "s3_configured": true, "backup_succeeded": true },
                "warnings": [format!("m{}", self.mark)],
            }),
            "/hub/settings" => json!({ "timezone": "Asia/Jakarta", "quiet_enabled": self.quiet.is_some(), "quiet_start": self.quiet.map_or("23:00", |[start, _]| start), "quiet_end": self.quiet.map_or("07:00", |[_, end]| end), "digest_time": "08:00", "on_call_label": format!("m{}", self.mark) }),
            "/hosts" => page(self.servers.iter().map(|(id, one)| (id.clone(), server(id, one))).collect()),
            "/events" if query.contains_key("host_id") => json!({ "items": [], "next_cursor": null }),
            "/events" => json!({ "items": [{ "id": self.ever.len(), "ts": stamp(START), "kind": "k", "level": "info", "text": format!("{} {}", self.ever.len(), self.alerts.len()) }], "next_cursor": null }),
            "/incidents/summary" => {
                let count = |status: &str| self.alerts.values().filter(|alert| alert.status == status).count();
                json!({ "open": count("open"), "ack": count("ack"), "resolved": count("resolved") })
            }
            "/incidents" => {
                let of = |alert: &Alert| alert.status == query["status"];
                let ids = self.alerts.iter().filter(|(_, alert)| of(alert)).map(|(id, _)| id);
                json!({ "items": ids.map(|id| self.alert(id)).collect::<Vec<_>>(), "next_cursor": null })
            }
            "/silences" => page(vec![("sil_1".into(), json!({ "id": "sil_1", "starts_at": stamp(START), "ends_at": stamp(self.silent_until), "created_at": stamp(START), "active": true, "reason": format!("m{}", self.muted) }))]),
            "/maintenance-windows" => page(vec![("mnt_1".into(), json!({
                "id": "mnt_1", "name": format!("m{}", self.muted), "kind": "once", "enabled": true, "active_now": false,
                "next_runs": self.window_until.iter().map(|end| json!({ "starts_at": stamp(START), "ends_at": stamp(*end) })).collect::<Vec<_>>(),
                "affects": { "rules": "*", "hosts": if self.window_until.is_some() { json!("*") } else { json!([]) }, "groups": if self.grouped { vec!["grp_1"] } else { vec![] } },
            }))]),
            "/checks" => page(self.results.iter().map(|(id, n)| (id.clone(), json!({
                "id": id, "name": id, "type": "tcp", "target": "x", "group": { "id": "grp_1", "name": "g" }, "interval_seconds": 60, "timeout_seconds": 5, "retries": 1,
                "status": "ok", "paused": false, "uptime": {}, "created_at": stamp(START), "last_result": n.map(result),
            }))).collect()),
            "/metrics/sparklines" => {
                let hosts: BTreeMap<_, _> = self.ever.iter().map(|id| (id, [1.0])).collect();
                json!({ "from": stamp(START), "to": stamp(START), "step_seconds": 1, "hosts": hosts })
            }
            other => {
                let parts: Vec<&str> = other.split('/').collect();
                match parts[1..] {
                    ["hosts", id, "series"] => match self.servers.get(id) {
                        Some(one) => json!({ "host_id": id, "from": stamp(START), "to": stamp(START), "step_seconds": 60, "buckets": [], "series": [{ "metric": one.status, "unit": query["range"], "avg": [], "max": [] }] }),
                        None => return refused(404, "not_found"),
                    },
                    ["incidents", id] if self.alerts.contains_key(id) => json!({
                        "incident": self.alert(id), "runbook": "", "runbook_steps": [], "checked_steps": [], "timeline": [], "timeline_truncated": false, "suppressed": [],
                    }),
                    _ => return refused(404, "not_found"),
                }
            }
        };
        (200, body.to_string())
    }

    pub fn write(&mut self, path: &str) -> (u16, String) {
        if self.refuses || self.revoked || self.failing == Some("") {
            return self.answer("/api/v1/me");
        }
        let parts: Vec<&str> = path.split('/').collect();
        let status = match parts[5] {
            "acknowledge" => "ack",
            "resolve" => "resolved",
            _ => "open",
        };
        if self.move_alert(parts[4], status) {
            (200, self.alert(parts[4]).to_string())
        } else {
            (404, "{}".into())
        }
    }
}

pub fn result(n: u64) -> Value {
    json!({ "ts": stamp(START + n as i64), "probe": "hub", "ok": true, "latency_ms": n })
}

fn latest(server: &Server) -> Value {
    if server.online {
        json!({ "sampled_at": stamp(server.sampled), "cpu_pct": 1.0 })
    } else {
        Value::Null
    }
}

fn server(id: &str, one: &Server) -> Value {
    json!({
        "id": id, "name": one.name, "group": { "id": "grp_1", "name": "g" }, "tags": [], "status": one.status, "status_reason": format!("r{}", one.rev),
        "paused": false, "latest": latest(one), "open_incident_count": 0, "created_at": stamp(START),
        "presence": { "state": if one.online { "online" } else { "offline" }, "clock_skewed": false, "offline_since": one.offline_since.map(stamp) },
    })
}
