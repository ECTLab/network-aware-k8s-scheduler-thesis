from flask import Flask, jsonify
import requests
import time
import os
import socket

app = Flask(__name__)

SERVICE_B_URL = os.getenv(
    "SERVICE_B_URL",
    "http://service-b:5000/work"
)

SERVICE_C_URL = os.getenv(
    "SERVICE_C_URL",
    "http://service-c:5000/work"
)


@app.route("/")
def home():
    return jsonify({
        "service": "service-a",
        "message": "Thesis microservice application is running"
    })


@app.route("/request")
def process_request():
    total_start = time.perf_counter()

    hostname = socket.gethostname()

    # Request to Service B
    b_start = time.perf_counter()

    response_b = requests.get(
        SERVICE_B_URL,
        timeout=5
    )

    b_time = (
        time.perf_counter() - b_start
    ) * 1000

    # Request to Service C
    c_start = time.perf_counter()

    response_c = requests.get(
        SERVICE_C_URL,
        timeout=5
    )

    c_time = (
        time.perf_counter() - c_start
    ) * 1000

    total_time = (
        time.perf_counter() - total_start
    ) * 1000

    return jsonify({
        "service": "service-a",
        "hostname": hostname,

        "service_b_response":
            response_b.json(),

        "service_c_response":
            response_c.json(),

        "service_b_time_ms":
            round(b_time, 3),

        "service_c_time_ms":
            round(c_time, 3),

        "total_response_time_ms":
            round(total_time, 3)
    })


@app.route("/health")
def health():
    return jsonify({
        "status": "ok",
        "service": "service-a"
    })


if __name__ == "__main__":
    app.run(
        host="0.0.0.0",
        port=5000
    )