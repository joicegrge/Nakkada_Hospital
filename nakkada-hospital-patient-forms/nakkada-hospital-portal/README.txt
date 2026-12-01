# Nakkada Mission Hospital – Patient Registry UI

## Run
Run the static frontend server from this folder and open `http://127.0.0.1:5500/login.html`:

```sh
python -m http.server 5500
```

The repository `.vscode/settings.json` points Live Server at this portal directory when opened from the repository root. The Go API runs independently on port 8080. Configure `CORS_ALLOWED_ORIGINS` in `backend/.env` if you use an origin other than `http://127.0.0.1:5500` or `http://localhost:5500`.

## MongoDB-backed clinical data
Patient and clinical records are read from and written to the authenticated Go API; the API stores structured records in MongoDB. The frontend keeps a temporary in-memory working copy only. Network or authorization failures are shown to the user and do not save patient records to browser storage.

Existing browser data is not deleted. An administrator can use **Import Browser Records** on `records.html` to import legacy localStorage records and IndexedDB attachments as historical data. The import is explicit and reports failures; it never removes source browser data. Review/import data from each browser that contains records. Historical rows are marked `HISTORICAL_IMPORT` because their original user attribution is unknown.

Uploaded patient documents are stored under `PATIENT_DOCUMENT_DIR` (default `backend/data/patient-documents`) and document metadata is kept in MongoDB. Keep this directory backed up and access-restricted. Do not expose it as a public static directory.

## Pages
- `index.html` – role-scoped dashboard using MongoDB statistics.
- `op-registration.html` – patient registration and OP workflow.
- `initial-assessment.html` – patient-linked assessment and document upload.
- `mental-status-exam.html` – separate patient-linked MSE records.
- `bed-allocation.html` – inpatient, ward and bed workflows.
- `records.html` – patient reports, linked records, documents and patient deletion.

The session gate controls frontend navigation, while the backend independently enforces authentication and permissions for patient and document APIs.
