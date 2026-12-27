"""Turn a generated homeserver.yaml into one that federates with another
throwaway Synapse over a self-signed TLS listener. Test use only.

usage: patch_config.py CONFIG CLIENT_PORT FED_PORT CERT KEY [BIND ...]
"""

import sys

import yaml

path, client_port, fed_port, cert, key = sys.argv[1:6]
bind = sys.argv[6:] or ["0.0.0.0"]

with open(path) as f:
    cfg = yaml.safe_load(f)

cfg["listeners"] = [
    {
        "port": int(client_port),
        "type": "http",
        "tls": False,
        "x_forwarded": False,
        "bind_addresses": bind,
        "resources": [{"names": ["client"], "compress": False}],
    },
    {
        "port": int(fed_port),
        "type": "http",
        "tls": True,
        "bind_addresses": bind,
        "resources": [{"names": ["federation"], "compress": False}],
    },
]
cfg["tls_certificate_path"] = cert
cfg["tls_private_key_path"] = key
# Both servers use self-signed certs and private addresses.
cfg["federation_verify_certificates"] = False
cfg["ip_range_blacklist"] = []
# Fetch signing keys from the other server directly, never from matrix.org.
cfg["trusted_key_servers"] = []
cfg["suppress_key_server_warning"] = True
cfg["report_stats"] = False

with open(path, "w") as f:
    yaml.safe_dump(cfg, f, sort_keys=False)
