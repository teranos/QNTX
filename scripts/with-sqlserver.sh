#!/usr/bin/env bash
# 「[Opus 5.6] Run a command against a SQL Server of its own, in a container, with」
# 「[Opus 5.6] QNTX_AZURESQL naming it, and remove it when the command ends. Azure SQL is the」
# 「[Opus 5.6] same engine, and has no server to download.」
#
#   「[Opus 5.6] scripts/with-sqlserver.sh go test ./...」
set -euo pipefail

if [ $# -lt 1 ]; then
    echo "usage: $0 <command...>" >&2
    exit 2
fi
image=mcr.microsoft.com/mssql/server:2022-CU14-ubuntu-22.04
password="Qntx-$(openssl rand -hex 12)"

container=$(docker run -d --rm -e ACCEPT_EULA=Y -e MSSQL_PID=Developer -e "MSSQL_SA_PASSWORD=$password" -p 127.0.0.1::1433 "$image")
trap 'docker rm -f "$container" >/dev/null' EXIT
port=$(docker inspect -f '{{(index (index .NetworkSettings.Ports "1433/tcp") 0).HostPort}}' "$container")

ready=
for _ in $(seq 60); do
    if docker exec "$container" /opt/mssql-tools18/bin/sqlcmd -C -S localhost -U sa -P "$password" -Q "SELECT 1" >/dev/null 2>&1; then
        ready=yes
        break
    fi
    sleep 2
done
if [ -z "$ready" ]; then
    docker logs "$container" >&2
    echo "SQL Server did not answer within two minutes" >&2
    exit 1
fi

export QNTX_AZURESQL="Server=tcp:127.0.0.1,$port;Database=master;User Id=sa;Password=$password;Encrypt=true;TrustServerCertificate=true"
"$@"
