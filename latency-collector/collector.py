from flask import Flask, request, jsonify
import sqlite3
import os
from datetime import datetime, timezone


app = Flask(__name__)

DB_PATH = os.getenv(
    "DB_PATH",
    "/data/latency.db"
)


def get_connection():
    connection = sqlite3.connect(DB_PATH)
    connection.row_factory = sqlite3.Row
    return connection


def initialize_database():
    os.makedirs(
        os.path.dirname(DB_PATH),
        exist_ok=True
    )

    connection = get_connection()

    connection.execute("""
        CREATE TABLE IF NOT EXISTS measurements (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            timestamp TEXT NOT NULL,
            source_node TEXT NOT NULL,
            destination_node TEXT NOT NULL,
            destination_ip TEXT,
            rtt_ms REAL,
            status TEXT NOT NULL,
            received_at TEXT NOT NULL
        )
    """)

    connection.execute("""
        CREATE INDEX IF NOT EXISTS
        idx_measurement_pair_time
        ON measurements (
            source_node,
            destination_node,
            timestamp
        )
    """)

    connection.commit()
    connection.close()


@app.route("/health")
def health():
    return jsonify({
        "status": "ok",
        "service": "latency-collector"
    })


@app.route("/measurements", methods=["POST"])
def add_measurement():

    data = request.get_json()

    required_fields = [
        "timestamp",
        "source_node",
        "destination_node",
        "status"
    ]

    for field in required_fields:
        if field not in data:
            return jsonify({
                "error": f"Missing field: {field}"
            }), 400

    received_at = datetime.now(
        timezone.utc
    ).isoformat()

    connection = get_connection()

    cursor = connection.execute("""
        INSERT INTO measurements (
            timestamp,
            source_node,
            destination_node,
            destination_ip,
            rtt_ms,
            status,
            received_at
        )
        VALUES (?, ?, ?, ?, ?, ?, ?)
    """, (
        data["timestamp"],
        data["source_node"],
        data["destination_node"],
        data.get("destination_ip"),
        data.get("rtt_ms"),
        data["status"],
        received_at
    ))

    measurement_id = cursor.lastrowid

    connection.commit()
    connection.close()

    return jsonify({
        "stored": True,
        "id": measurement_id
    }), 201


@app.route("/measurements", methods=["GET"])
def get_measurements():

    limit = request.args.get(
        "limit",
        default=50,
        type=int
    )

    limit = min(max(limit, 1), 1000)

    source = request.args.get("source")
    destination = request.args.get("destination")

    query = """
        SELECT *
        FROM measurements
    """

    conditions = []
    parameters = []

    if source:
        conditions.append("source_node = ?")
        parameters.append(source)

    if destination:
        conditions.append("destination_node = ?")
        parameters.append(destination)

    if conditions:
        query += " WHERE " + " AND ".join(conditions)

    query += """
        ORDER BY id DESC
        LIMIT ?
    """

    parameters.append(limit)

    connection = get_connection()

    rows = connection.execute(
        query,
        parameters
    ).fetchall()

    connection.close()

    return jsonify(
        [dict(row) for row in rows]
    )


@app.route("/latest", methods=["GET"])
def latest_measurements():

    connection = get_connection()

    rows = connection.execute("""
        SELECT m.*
        FROM measurements m
        INNER JOIN (
            SELECT
                source_node,
                destination_node,
                MAX(id) AS max_id
            FROM measurements
            GROUP BY
                source_node,
                destination_node
        ) latest
        ON m.id = latest.max_id

        ORDER BY
            m.source_node,
            m.destination_node
    """).fetchall()

    connection.close()

    return jsonify(
        [dict(row) for row in rows]
    )


@app.route("/stats", methods=["GET"])
def stats():

    connection = get_connection()

    total = connection.execute("""
        SELECT COUNT(*)
        FROM measurements
    """).fetchone()[0]

    pairs = connection.execute("""
        SELECT COUNT(*)
        FROM (
            SELECT DISTINCT
                source_node,
                destination_node
            FROM measurements
        )
    """).fetchone()[0]

    connection.close()

    return jsonify({
        "total_measurements": total,
        "node_pairs": pairs
    })


if __name__ == "__main__":

    initialize_database()

    app.run(
        host="0.0.0.0",
        port=8000
    )