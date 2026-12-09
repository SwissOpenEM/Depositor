# OpenEM Depositor of EM data to International Repositories

This repository provides a depositor app backend on top of SciCat frontend that allows users to seamlessly  deposit their data to OneDep system. OneDep covers depositions to PDB end EMDB.  

This depositor is designed for Swiss OpenEm project and supports only depositions to OneDep that are experimentally based on methods covered by Electron Microscopes.

## Files necessary for a deposition

OneDep defines an obligatory set of files required to create a deposition based on the specific method. Subsequently, same files are necessary for this depositor too.  
Additionally, the user can provide an extra file with metadata that will be accepted by the depositor and appended to the deposition. This metadata file must be in json format and follow the [OSC-EM schema](https://github.com/osc-em/OSCEM_Schemas) supported by OpenEM. Once provided, this metadata will be automatically [converted to mmCIF format](https://github.com/osc-em/converter-OSCEM-to-mmCIF) accepted by OneDep. If deposition is destined to PDB, a new mmCIF file will be created containing both metadata and coordinates model provided by the user. For EMDB depositions a brand new mmCIF file will be created.  

In OneDep user needs to manually provide the pixel spacing. Here user is not required to do it, as the [headers definition](https://bio3d.colorado.edu/imod/betaDoc/mrc_format.txt) of _.mrc_ files provide this information.  

`pixel_spacing_{x/y/z} = cell_dimensions_{x/y/z} / sampling_unit_cell_{x/y/z}`

## Running a depositor

### Running the container using Docker Compose

The Depositor service can be run in a docker container and be deployed using docker compose.

```bash
docker compose up -d
```

Set `SCICAT_FRONTEND_URL` in a `.env` file next to `docker-compose.yaml` to allow calls from your frontend. Docker Compose passes this value to the service as `ALLOW_ORIGINS`.
Depositor listens on port 8080 by default; the supplied Docker Compose configuration exposes it on host port 8888.

Depositor is using the [SciCat frontend](https://github.com/SwissOpenEM/frontend/tree/psi-deployment-openem). SciCat Project promotes using a central environment for development - [SciCatLive](https://github.com/SciCatProject/scicatlive/), which significantly simplifies the set up. There, frontend is [configured](https://github.com/SciCatProject/scicatlive/blob/main/services/frontend/.env) to run on localhost:4200 port, but this can be changed. In this case the CORS setting of depositor need to be changed as well.

### Environment configuration

The application reads the following environment variables, defined in [config.go](internal/core/config.go):

| Variable | Description | Default value |
| --- | --- | --- |
| `PORT` | HTTP server listening port. | `8080` |
| `ALLOW_ORIGINS` | Single frontend origin allowed by CORS. | `http://localhost:4200` |
| `ONEDEP_API_BASE_URL` | Base URL of the OneDep API. | `https://onedep-depui-test.wwpdb.org/deposition/api/v1` |
| `ONEDEP_TZ` | IANA time zone for OneDep timestamps. Use the TZ of the OneDep-server defined in `ONEDEP_API_BASE_URL` | `America/New_York` |
| `ONEDEP_TIMEOUT` | OneDep HTTP request timeout in seconds. | `30` |
| `ONEDEP_COUNTRY` | OneDep country setting. Use the matching `ONEDEP_API_BASE_URL` depending on the country | `United States` |
| `LOG_LEVEL` | Logging verbosity: `Debug`, `Info`, `Warning`, or `Error` (case-sensitive). | `Debug` |
| `DATA_DIR` | Directory containing conversion and schema data files. | `data` |
| `ALLOW_ORIGINS`. | None; must be set when using the supplied Compose configuration. | `http://localhost:4200` or the value of `SCICAT_FRONTEND_URL` |

This `.env` example uses the application defaults, plus `SCICAT_FRONTEND_URL` for Docker Compose:

```dotenv
SCICAT_FRONTEND_URL=http://localhost:4200

# HTTP server port and allowed frontend origin (a single origin).
PORT=8080
ALLOW_ORIGINS=http://localhost:4200

# OneDep API endpoint, IANA time zone, request timeout in seconds, and country.
ONEDEP_API_BASE_URL=https://onedep-depui-test.wwpdb.org/deposition/api/v1
ONEDEP_TZ=America/New_York
ONEDEP_TIMEOUT=30
ONEDEP_COUNTRY="United States"

# Log level: Debug, Info, Warning, or Error (case-sensitive).
LOG_LEVEL=Debug

# Directory containing conversion and schema data files.
DATA_DIR=data
```

Defaults apply only when a variable is unset, not when it is empty. `PORT` and `ONEDEP_TIMEOUT` must be integers, and `ONEDEP_TZ` must be a valid time zone; invalid values prevent startup.

Docker Compose uses `.env` for variable substitution but does not automatically pass every variable to the container. To pass the additional settings above, add this under the `depositor` service in [docker-compose.yaml](docker-compose.yaml):

```yaml
    env_file:
      - .env
```

The existing `environment` entries take precedence over `env_file`: `PORT` remains 8080 and `ALLOW_ORIGINS` comes from `SCICAT_FRONTEND_URL`. Changing the container port also requires updating the port mapping.

## Limitations

* The default OneDep API URL points to a [test server](https://onedep-depui-test.wwpdb.org/). Set `ONEDEP_API_BASE_URL` to use a different endpoint.
* Additional Endpoint will be implemented to create deposition in EMPIAR for raw datasets. This is expected by March 2025, as described on our [Project Timeline](https://swissopenem.github.io/timeline/).
* Authorization with ORCID Id is not supported yet, requires a jwt token that needs to be created by user.
