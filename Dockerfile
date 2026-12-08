FROM golang:1.26-alpine AS builder

# Set destination for COPY
WORKDIR /app

# install installation tools
RUN apk add --no-cache curl

# Download Go modules
COPY go.mod go.sum ./
RUN go mod download

# Copy the source code. Note the slash at the end, as explained in
# https://docs.docker.com/reference/dockerfile/#copy
COPY ./api ./api
COPY ./cmd ./cmd
COPY ./depositions ./depositions
COPY ./internal ./internal


# Download conversions.csv from OSCEM GitHub repository
RUN mkdir -p ./data && \
    curl -L https://raw.githubusercontent.com/osc-em/Converter/main/csv/pdb_conversions.csv -o ./data/conversions.csv

COPY ./data/mmcif_pdbx_v50.dic ./data/mmcif_pdbx_v50.dic
COPY ./data/empiar_deposition.schema.json ./data/empiar_deposition.schema.json

ARG VERSION=DEVELOPMENT_VERSION

# Build
RUN CGO_ENABLED=0 GOOS=linux go generate ./internal/webserver
RUN CGO_ENABLED=0 GOOS=linux go build -C ./cmd/openem-depositor-service/ -v -o /app/depositor  -ldflags="-s -w  -X 'main.version=${VERSION}'"

# Stage 2: download pdb_extract 
FROM alpine:3.20 AS extractor

WORKDIR /opt/pdb_extract

RUN apk add --no-cache \
    bash \
    build-base \
    cmake \
    flex \
    bison \
    curl \
    tar

RUN apk add --no-cache curl tar
RUN VERSION=$(curl -s https://sw-tools.rcsb.org/apps/PDB_EXTRACT/pdb-extract-latest-version.txt) && \
    curl -LO https://sw-tools.rcsb.org/apps/PDB_EXTRACT/pdb_extract_prod_py-${VERSION}.tar.gz && \
    tar -xzf pdb_extract_prod_py-${VERSION}.tar.gz && \
    cd "./pdb_extract_prod_py-${VERSION}" && \
    bash install.sh


# Final stage using slim because maxit is incompatible with alpine
FROM ubuntu:24.04 AS final

WORKDIR /app

# Install system dependencies
RUN apt-get update && apt-get install -y --no-install-recommends python3 python3-pip python-is-python3  && rm -rf /var/lib/apt/lists/*

# Copy Go app
COPY --from=builder /app/depositor /app/depositor
COPY --from=builder /app/data/conversions.csv /app/data/conversions.csv
COPY --from=builder /app/data/mmcif_pdbx_v50.dic /app/data/mmcif_pdbx_v50.dic
#WILL REMOVE LATER
COPY --from=builder /app/data/empiar_deposition.schema.json /app/data/empiar_deposition.schema.json
# Copy extracted pdb_extract directory
COPY --from=extractor /opt/pdb_extract/pdb_extract_prod_py-* /app/scripts/


# Set up pdb_extract environment
WORKDIR /app/scripts
RUN python -m pip install --no-cache-dir --break-system-packages -r REQUIREMENTS.txt

WORKDIR /app

ENV PORT=8080
ENV ALLOW_ORIGINS=http://localhost:4200
ENV RCSBROOT=/app/scripts/packages/maxit-v11.300-prod-src

EXPOSE 8080

CMD ["./depositor"]
