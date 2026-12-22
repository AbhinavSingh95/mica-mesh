"""Run the packaged Controller on loopback with temporary credentials."""
import http.client
import json
import os
from pathlib import Path
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import time


def service_ports():
    with socket.socket() as api, socket.socket() as control:
        for listener in (api, control):
            listener.bind(("127.0.0.1", 0))
        return api.getsockname()[1], control.getsockname()[1]


def check(cli, state):
    cert = state / "server.crt"
    subprocess.run([
        "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
        "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
        "-out", cert, "-keyout", state / "server.key",
    ], check=True, stderr=subprocess.DEVNULL)
    owner = subprocess.check_output([cli, "owner-key", state], text=True).strip()
    tls = ssl.create_default_context(cafile=cert)
    port, control_port = service_ports()

    def request(method, path, key, body=None):
        client = http.client.HTTPSConnection("127.0.0.1", port, context=tls, timeout=3)
        headers = {"Content-Type": "application/json"}
        if key:
            headers["Authorization"] = "Bearer " + key
        try:
            client.request(method, path, body, headers)
            response = client.getresponse()
            return response.status, json.load(response)
        finally:
            client.close()

    process = subprocess.Popen([
        cli, "controller", "--plain", "--remote", state,
        "--session-listen", "127.0.0.1:0",
        "--controller-listen", f"127.0.0.1:{control_port}",
        "--http-listen", f"127.0.0.1:{port}",
    ])
    try:
        deadline = time.monotonic() + 10
        while True:
            try:
                status, models = request("GET", "/v1/models", owner)
                break
            except ConnectionRefusedError:
                if process.poll() is not None or time.monotonic() >= deadline:
                    raise
                time.sleep(0.05)
        assert status == 200 and models == {"object": "list", "data": []}
        model = "qwen2.5-0.5b-instruct-q4_k_m"
        status, detail = request("GET", "/v1/models/" + model, owner)
        assert status == 404 and detail["error"]["code"] == "model_not_found"
        for method, path in [("GET", "/v1/models"), ("GET", "/v1/models/" + model),
                             ("POST", "/v1/chat/completions"), ("POST", "/v1/responses")]:
            for key in (None, "wrong"):
                status, error = request(method, path, key, "{}")
                assert status == 401 and error["error"]["code"] == "invalid_api_key"
        body = {"model": model, "messages": [{"role": "user", "content": "Hello"}]}
        status, error = request("POST", "/v1/chat/completions", owner, json.dumps(body))
        assert status == 503 and error["error"]["code"] == "mesh_unavailable"
        body = {"model": model, "input": "Hello", "store": False}
        status, error = request("POST", "/v1/responses", owner, json.dumps(body))
        assert status == 503 and error["error"]["code"] == "mesh_unavailable"
    finally:
        process.send_signal(signal.SIGINT)
        try:
            assert process.wait(timeout=10) == 0
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
            raise


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        os.environ["HOME"] = directory
        check(Path(sys.argv[1]).resolve(), Path(directory))
