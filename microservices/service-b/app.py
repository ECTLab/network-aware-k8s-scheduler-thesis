from flask import Flask, jsonify
import socket
import time

app = Flask(__name__)

@app.route("/work")
def work():
    start = time.perf_counter()

    hostname = socket.gethostname()

    processing_time = time.perf_counter() - start

    return jsonify({
        "service": "service-b",
        "hostname": hostname,
        "processing_time_ms": round(processing_time * 1000, 3),
        "message": "Response from Service B"
    })


@app.route("/health")
def health():
    return jsonify({
        "status": "ok",
        "service": "service-b"
    })


if __name__ == "__main__":
    app.run(host="0.0.0.0", port=5000)