import os
import re
import json
import time
import ssl
import subprocess
import urllib.request
import urllib.parse
from datetime import datetime, timezone


# --------------------------------------------------
# Basic configuration
# --------------------------------------------------

NODE_NAME = os.environ["NODE_NAME"]

SAMPLE_INTERVAL = float(
    os.getenv("SAMPLE_INTERVAL", "2")
)

TARGET_REFRESH_SECONDS = float(
    os.getenv("TARGET_REFRESH_SECONDS", "30")
)

COLLECTOR_URL = os.getenv(
    "COLLECTOR_URL",
    "http://latency-collector:8000/measurements"
)


# --------------------------------------------------
# Kubernetes API configuration
# --------------------------------------------------

KUBERNETES_API_HOST = os.environ[
    "KUBERNETES_SERVICE_HOST"
]

KUBERNETES_API_PORT = os.environ.get(
    "KUBERNETES_SERVICE_PORT_HTTPS",
    "443"
)

SERVICE_ACCOUNT_PATH = (
    "/var/run/secrets/kubernetes.io/serviceaccount"
)

TOKEN_PATH = (
    f"{SERVICE_ACCOUNT_PATH}/token"
)

CA_PATH = (
    f"{SERVICE_ACCOUNT_PATH}/ca.crt"
)


# --------------------------------------------------
# Discover current Worker IP addresses
# --------------------------------------------------

def discover_targets():

    with open(
        TOKEN_PATH,
        "r",
        encoding="utf-8"
    ) as file:

        token = file.read().strip()

    query = urllib.parse.urlencode({
        "labelSelector": "thesis-worker=true"
    })

    url = (
        f"https://{KUBERNETES_API_HOST}:"
        f"{KUBERNETES_API_PORT}"
        f"/api/v1/nodes?"
        f"{query}"
    )

    request = urllib.request.Request(
        url,
        headers={
            "Authorization":
                f"Bearer {token}"
        }
    )

    ssl_context = (
        ssl.create_default_context(
            cafile=CA_PATH
        )
    )

    with urllib.request.urlopen(
        request,
        context=ssl_context,
        timeout=5
    ) as response:

        data = json.load(response)

    targets = {}

    for node in data["items"]:

        node_name = (
            node["metadata"]["name"]
        )

        # Do not ping the current node itself
        if node_name == NODE_NAME:
            continue

        internal_ip = None

        for address in (
            node["status"]["addresses"]
        ):

            if (
                address["type"]
                == "InternalIP"
            ):

                internal_ip = (
                    address["address"]
                )

                break

        if internal_ip is not None:

            targets[node_name] = (
                internal_ip
            )

    return targets


# --------------------------------------------------
# Measure RTT using ping
# --------------------------------------------------

def measure_rtt(ip_address):

    command = [
        "ping",
        "-c",
        "1",
        "-W",
        "1",
        ip_address
    ]

    result = subprocess.run(
        command,
        capture_output=True,
        text=True
    )

    if result.returncode != 0:
        return None

    summary_match = re.search(
        r"(?:rtt|round-trip).*=\s*"
        r"([\d.]+)/([\d.]+)/([\d.]+)/([\d.]+)",
        result.stdout
    )

    if summary_match:

        return float(
            summary_match.group(2)
        )

    time_match = re.search(
        r"time[=<]([\d.]+)\s*ms",
        result.stdout
    )

    if time_match:

        return float(
            time_match.group(1)
        )

    return None


# --------------------------------------------------
# Send measurement to Collector
# --------------------------------------------------

def send_to_collector(record):

    payload = json.dumps(
        record
    ).encode("utf-8")

    request = urllib.request.Request(
        COLLECTOR_URL,
        data=payload,
        headers={
            "Content-Type":
                "application/json"
        },
        method="POST"
    )

    try:

        with urllib.request.urlopen(
            request,
            timeout=2
        ) as response:

            return (
                response.status == 201
            )

    except Exception as error:

        print(
            f"Collector error: {error}",
            flush=True
        )

        return False


# --------------------------------------------------
# Main program
# --------------------------------------------------

print(
    f"Latency Agent started on "
    f"node: {NODE_NAME}",
    flush=True
)

print(
    f"Sampling interval: "
    f"{SAMPLE_INTERVAL} seconds",
    flush=True
)

print(
    f"Target refresh interval: "
    f"{TARGET_REFRESH_SECONDS} seconds",
    flush=True
)


targets = {}

last_target_refresh = 0


while True:

    current_time = (
        time.monotonic()
    )

    # Refresh Node IP addresses periodically
    if (
        not targets
        or
        current_time
        - last_target_refresh
        >= TARGET_REFRESH_SECONDS
    ):

        try:

            new_targets = (
                discover_targets()
            )

            if new_targets:

                targets = new_targets

                print(
                    f"Discovered targets: "
                    f"{targets}",
                    flush=True
                )

            last_target_refresh = (
                current_time
            )

        except Exception as error:

            print(
                f"Target discovery error: "
                f"{error}",
                flush=True
            )

    # Measure RTT to every other Worker
    for (
        destination_node,
        destination_ip
    ) in targets.items():

        rtt = measure_rtt(
            destination_ip
        )

        timestamp = (
            datetime.now(
                timezone.utc
            ).isoformat()
        )

        if rtt is not None:

            record = {
                "timestamp":
                    timestamp,

                "source_node":
                    NODE_NAME,

                "destination_node":
                    destination_node,

                "destination_ip":
                    destination_ip,

                "rtt_ms":
                    round(rtt, 3),

                "status":
                    "ok"
            }

        else:

            record = {
                "timestamp":
                    timestamp,

                "source_node":
                    NODE_NAME,

                "destination_node":
                    destination_node,

                "destination_ip":
                    destination_ip,

                "rtt_ms":
                    None,

                "status":
                    "failed"
            }

        print(
            json.dumps(record),
            flush=True
        )

        send_to_collector(
            record
        )

    time.sleep(
        SAMPLE_INTERVAL
    )