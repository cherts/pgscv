// Package collector is a pgSCV collectors
package collector

import (
	"strconv"

	"github.com/cherts/pgscv/internal/log"
	"github.com/cherts/pgscv/internal/model"
	"github.com/cherts/pgscv/internal/store"
	"github.com/prometheus/client_golang/prometheus"
)

const (
	// Query for Postgres version 9.6 and older.
	postgresReplicationQuery96 = "SELECT COALESCE('slot:' || s.slot_name, 'pid:' || r.pid::text) AS sender_id, " +
		"COALESCE(host(client_addr), '127.0.0.1') AS client_addr, " +
		"COALESCE(client_port, '0') AS client_port, " +
		"usename AS user, application_name, state, " +
		"CASE WHEN pg_is_in_recovery() THEN COALESCE(pg_xlog_location_diff(pg_last_xlog_receive_location(), sent_location), 0) " +
		"ELSE COALESCE(pg_xlog_location_diff(pg_current_xlog_location(), sent_location), 0) END AS pending_lag_bytes, " +
		"COALESCE(pg_xlog_location_diff(sent_location, write_location), 0) AS write_lag_bytes, " +
		"COALESCE(pg_xlog_location_diff(write_location, flush_location), 0) AS flush_lag_bytes, " +
		"COALESCE(pg_xlog_location_diff(flush_location, replay_location), 0) AS replay_lag_bytes, " +
		"CASE WHEN pg_is_in_recovery() THEN COALESCE(pg_xlog_location_diff(pg_last_xlog_replay_location(), replay_location), 0) " +
		"ELSE COALESCE(pg_xlog_location_diff(pg_current_xlog_location(), replay_location), 0) END AS total_lag_bytes, " +
		"NULL::numeric AS write_lag_seconds, NULL::numeric AS flush_lag_seconds, " +
		"NULL::numeric AS replay_lag_seconds, NULL::numeric AS total_lag_seconds " +
		"FROM pg_catalog.pg_stat_replication r LEFT JOIN pg_catalog.pg_replication_slots s ON s.active_pid = r.pid"

	// Query for Postgres versions from 10 and newer.
	postgresReplicationQueryLatest = "SELECT COALESCE('slot:' || s.slot_name, 'pid:' || r.pid::text) AS sender_id, " +
		"COALESCE(host(client_addr), '127.0.0.1') AS client_addr, " +
		"COALESCE(client_port, '0') AS client_port, " +
		"usename AS user, application_name, state, " +
		"CASE WHEN pg_is_in_recovery() THEN COALESCE(abs(pg_wal_lsn_diff(pg_last_wal_receive_lsn(), sent_lsn)), 0) " +
		"ELSE COALESCE(pg_wal_lsn_diff(pg_current_wal_lsn(), sent_lsn), 0) END AS pending_lag_bytes, " +
		"COALESCE(pg_wal_lsn_diff(sent_lsn, write_lsn), 0) AS write_lag_bytes, " +
		"COALESCE(pg_wal_lsn_diff(write_lsn, flush_lsn), 0) AS flush_lag_bytes, " +
		"COALESCE(pg_wal_lsn_diff(flush_lsn, replay_lsn), 0) AS replay_lag_bytes, " +
		"CASE WHEN pg_is_in_recovery() THEN COALESCE(pg_wal_lsn_diff(pg_last_wal_replay_lsn(), replay_lsn), 0) " +
		"ELSE COALESCE(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn), 0) END AS total_lag_bytes, " +
		"COALESCE(EXTRACT(EPOCH FROM write_lag), 0) AS write_lag_seconds, " +
		"COALESCE(EXTRACT(EPOCH FROM flush_lag), 0) AS flush_lag_seconds, " +
		"COALESCE(EXTRACT(EPOCH FROM replay_lag), 0) AS replay_lag_seconds, " +
		"COALESCE(EXTRACT(EPOCH FROM write_lag+flush_lag+replay_lag), 0) AS total_lag_seconds " +
		"FROM pg_catalog.pg_stat_replication r LEFT JOIN pg_catalog.pg_replication_slots s ON s.active_pid = r.pid"

	// Query for Aurora Postgres versions
	// See https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora_replica_status.html
	postgresAuroraReplicationQueryLatest = "SELECT 'aurora:' || server_id AS sender_id, " +
		"server_id AS client_addr, server_id AS application_name," +
		"0 AS client_port, 'system' AS user, " +
		"CASE WHEN 'MASTER_SESSION_ID' = session_id THEN 'writer' ELSE 'reader' END AS state, " +
		"highest_lsn_rcvd - durable_lsn AS total_lag_bytes, " +
		"(replica_lag_in_msec / 1000)::int AS replay_lag_seconds, " +
		"(replica_lag_in_msec / 1000)::int AS total_lag_seconds " +
		"FROM pg_catalog.aurora_replica_status() WHERE session_id <> 'MASTER_SESSION_ID'"
)

type postgresReplicationCollector struct {
	labelNames      []string
	lagbytes        typedDesc
	lagseconds      typedDesc
	lagtotalbytes   typedDesc
	lagtotalseconds typedDesc
}

// NewPostgresReplicationCollector returns a new Collector exposing postgres replication stats.
// For details see https://www.postgresql.org/docs/current/monitoring-stats.html#PG-STAT-REPLICATION-VIEW
func NewPostgresReplicationCollector(constLabels labels, settings model.CollectorSettings) (Collector, error) {
	senderLabels := []string{"client_addr", "client_port", "user", "application_name", "state", "sender_id"}
	phaseLabels := append(senderLabels, "lag")

	return &postgresReplicationCollector{
		labelNames: senderLabels,
		lagbytes: newBuiltinTypedDesc(
			descOpts{"postgres", "replication", "lag_bytes", "Number of bytes standby is behind than primary in each WAL processing phase.", 0},
			prometheus.GaugeValue,
			phaseLabels, constLabels,
			settings.Filters,
		),
		lagseconds: newBuiltinTypedDesc(
			descOpts{"postgres", "replication", "lag_seconds", "Number of seconds standby is behind than primary in each WAL processing phase.", 0},
			prometheus.GaugeValue,
			phaseLabels, constLabels,
			settings.Filters,
		),
		lagtotalbytes: newBuiltinTypedDesc(
			descOpts{"postgres", "replication", "lag_all_bytes", "Number of bytes standby is behind than primary including all phases.", 0},
			prometheus.GaugeValue,
			senderLabels, constLabels,
			settings.Filters,
		),
		lagtotalseconds: newBuiltinTypedDesc(
			descOpts{"postgres", "replication", "lag_all_seconds", "Number of seconds standby is behind than primary including all phases.", 0},
			prometheus.GaugeValue,
			senderLabels, constLabels,
			settings.Filters,
		),
	}, nil
}

// Update method collects statistics, parse it and produces metrics that are sent to Prometheus.
func (c *postgresReplicationCollector) Update(config Config, ch chan<- prometheus.Metric) error {
	conn, err := store.New(config.ConnString, config.ConnTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Get replication stats.
	res, err := conn.Query(selectReplicationQuery(config.pgVersion))
	if err != nil {
		return err
	}

	c.collectStats(res, ch)
	return nil
}

func (c *postgresReplicationCollector) collectStats(res *model.PGResult, ch chan<- prometheus.Metric) {
	for _, stat := range parsePostgresReplicationStats(res, c.labelNames) {
		labels := []string{stat.clientaddr, stat.clientport, stat.user, stat.applicationName, stat.state, stat.senderID}
		if value, ok := stat.values["pending_lag_bytes"]; ok {
			ch <- c.lagbytes.newConstMetric(value, append(labels, "pending")...)
		}
		if value, ok := stat.values["write_lag_bytes"]; ok {
			ch <- c.lagbytes.newConstMetric(value, append(labels, "write")...)
		}
		if value, ok := stat.values["flush_lag_bytes"]; ok {
			ch <- c.lagbytes.newConstMetric(value, append(labels, "flush")...)
		}
		if value, ok := stat.values["replay_lag_bytes"]; ok {
			ch <- c.lagbytes.newConstMetric(value, append(labels, "replay")...)
		}
		if value, ok := stat.values["write_lag_seconds"]; ok {
			ch <- c.lagseconds.newConstMetric(value, append(labels, "write")...)
		}
		if value, ok := stat.values["flush_lag_seconds"]; ok {
			ch <- c.lagseconds.newConstMetric(value, append(labels, "flush")...)
		}
		if value, ok := stat.values["replay_lag_seconds"]; ok {
			ch <- c.lagseconds.newConstMetric(value, append(labels, "replay")...)
		}
		if value, ok := stat.values["total_lag_bytes"]; ok {
			ch <- c.lagtotalbytes.newConstMetric(value, labels...)
		}
		if value, ok := stat.values["total_lag_seconds"]; ok {
			ch <- c.lagtotalseconds.newConstMetric(value, labels...)
		}
	}
}

// postgresReplicationStat represents per-replica stats based on pg_stat_replication.
type postgresReplicationStat struct {
	senderID        string
	clientaddr      string
	clientport      string
	user            string
	applicationName string
	state           string
	values          map[string]float64
}

// parsePostgresReplicationStats parses PGResult and returns struct with stats values.
func parsePostgresReplicationStats(r *model.PGResult, labelNames []string) map[string]postgresReplicationStat {
	log.Debug("parse postgres replication stats")

	var stats = make(map[string]postgresReplicationStat)

	for _, row := range r.Rows {
		stat := postgresReplicationStat{values: map[string]float64{}}

		// collect label values
		for i, colname := range r.Colnames {
			switch string(colname.Name) {
			case "sender_id":
				stat.senderID = row[i].String
			case "client_addr":
				stat.clientaddr = row[i].String
			case "client_port":
				stat.clientport = row[i].String
			case "user":
				stat.user = row[i].String
			case "application_name":
				stat.applicationName = row[i].String
			case "state":
				stat.state = row[i].String
			}
		}

		// fetch data values from columns
		for i, colname := range r.Colnames {
			// skip columns if its value used as a label
			if stringsContains(labelNames, string(colname.Name)) {
				continue
			}

			// Skip empty (NULL) values.
			if !row[i].Valid {
				continue
			}

			// Get data value and convert it to float64 used by Prometheus.
			v, err := strconv.ParseFloat(row[i].String, 64)
			if err != nil {
				log.Errorf("invalid input, parse '%s' failed: %s; skip", row[i].String, err)
				continue
			}

			// Run column-specific logic
			switch string(colname.Name) {
			case "pending_lag_bytes":
				stat.values["pending_lag_bytes"] = v
			case "write_lag_bytes":
				stat.values["write_lag_bytes"] = v
			case "flush_lag_bytes":
				stat.values["flush_lag_bytes"] = v
			case "replay_lag_bytes":
				stat.values["replay_lag_bytes"] = v
			case "write_lag_seconds":
				stat.values["write_lag_seconds"] = v
			case "flush_lag_seconds":
				stat.values["flush_lag_seconds"] = v
			case "replay_lag_seconds":
				stat.values["replay_lag_seconds"] = v
			case "total_lag_bytes":
				stat.values["total_lag_bytes"] = v
			case "total_lag_seconds":
				stat.values["total_lag_seconds"] = v
			default:
				continue
			}
		}
		stats[stat.senderID] = stat
	}

	return stats
}

// selectReplicationQuery returns suitable replication query depending on passed version.
func selectReplicationQuery(version PostgresVersion) string {
	if version.IsAwsAurora {
		return postgresAuroraReplicationQueryLatest
	}
	switch {
	case version.Numeric < PostgresV10:
		return postgresReplicationQuery96
	default:
		return postgresReplicationQueryLatest
	}
}
