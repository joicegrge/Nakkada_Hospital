/* Nakkada Mission Hospital – MongoDB-backed clinical data access layer. */
(function (w) {
  'use strict';
  const K = {
    patients: 'patients',
    covers: 'covers',
    assess: 'assess',
    mse: 'mse',
    tickets: 'tickets',
    adm: 'adm',
    beds: 'beds',
    log: 'log'
  };
  const ENDPOINT = {patients:'patients',covers:'covers',assess:'assessments',mse:'mse',tickets:'tickets',adm:'admissions',beds:'beds',log:'bed-log'};
  const ID_FIELD = {patients:'patientId',covers:'coverId',assess:'assessmentId',mse:'mseId',tickets:'id',adm:'id',beds:'id',log:'id'};
  const memory = Object.create(null), baseline = Object.create(null), collectionErrors = Object.create(null), collectionLoads = Object.create(null); let readyError = null, sessionPromise = null, writeQueue = Promise.resolve();
  const empty = k => k === K.beds ? {} : [];
  const read = k => { if (collectionErrors[k]) throw collectionErrors[k]; if (!Object.prototype.hasOwnProperty.call(memory,k)) throw new Error('Patient data is not loaded from the hospital server.'); return memory[k]; };
  function api(path, options) { if (!w.NKAuth) return Promise.reject(new Error('Authentication service is unavailable.')); return w.NKAuth.request(path, options); }
  async function expect(response) { if (!response.ok) { let msg='Hospital data request failed ('+response.status+').'; try { const body=await response.json(); if(body&&body.error)msg=body.error; } catch(e){} throw new Error(msg); } return response; }
  function rowMap(value,k) { if(k===K.beds) return Object.entries(value||{}).map(([id,v])=>Object.assign({id},v)); return Array.isArray(value)?value:[]; }
  function clone(value){return JSON.parse(JSON.stringify(value));}
  function write(k,v) {
    if(!Object.prototype.hasOwnProperty.call(ENDPOINT,k)) throw new Error('Unsupported clinical data collection.');
    if(readyError) throw readyError;
    if(collectionErrors[k])throw collectionErrors[k];
    if(!Object.prototype.hasOwnProperty.call(memory,k))throw new Error('Patient data collection is not loaded.');
    const target=clone(v);
    const normalized=rowMap(target,k);normalized.forEach((row,index)=>{if(!row[ID_FIELD[k]]){const key=row.patientId||row.fileNumber||row.bedId||('row-'+index);row[ID_FIELD[k]]='LEGACY-'+String(key).replace(/[^a-zA-Z0-9_-]/g,'-');}});
    memory[k]=k===K.beds?Object.fromEntries(normalized.map(({id,...rest})=>[id,rest])):target;
    writeQueue=writeQueue.then(async()=>{
      const old=rowMap(baseline[k],k), next=rowMap(target,k), idField=ID_FIELD[k], before=new Map(old.map(x=>[String(x[idField]||''),x])), after=new Map(next.map(x=>[String(x[idField]||''),x]));
      for(const [id,row] of after){if(!id)throw new Error('Clinical record is missing its identifier.');const prev=before.get(id),path='/api/data/'+ENDPOINT[k]+'/'+encodeURIComponent(id);
        if(prev&&JSON.stringify(clinicalFields(prev))===JSON.stringify(clinicalFields(row)))continue;
        const response=prev?await api(path,{method:'PATCH',body:JSON.stringify(row)}):await api('/api/data/'+ENDPOINT[k],{method:'POST',body:JSON.stringify(row)});await expect(response);
        if(prev){
          const result=await response.json(),activity=result.activity;
          if(activity){
            const visible=rowMap(memory[k],k).find(item=>String(item[idField]||'')===id),saved=rowMap(baseline[k],k).find(item=>String(item[idField]||'')===id),events=[...(Array.isArray(row.activityLog)?row.activityLog:[]),...(visible&&Array.isArray(visible.activityLog)?visible.activityLog:[]),...(saved&&Array.isArray(saved.activityLog)?saved.activityLog:[]),activity],unique=new Map();
            events.forEach(event=>unique.set([event.userId||'',event.at||'',event.action||''].join('|'),event));
            row.activityLog=[...unique.values()].slice(-200);row.updatedAt=activity.at;row.updatedByName=activity.name;row.updatedByRole=activity.role;
            if(visible&&visible!==row){visible.activityLog=clone(row.activityLog);visible.updatedAt=row.updatedAt;visible.updatedByName=row.updatedByName;visible.updatedByRole=row.updatedByRole;}
          }
        }
      }
      for(const [id] of before)if(!after.has(id)){const response=await api('/api/data/'+ENDPOINT[k]+'/'+encodeURIComponent(id),{method:'DELETE'});await expect(response);}
      // Keep the comparison snapshot independent from the mutable in-memory rows.
      // Otherwise editing a row mutates both `before` and `after`, causing later
      // section saves (including Initial Assessment history fields) to be skipped.
      baseline[k]=clone(target);
    }).catch(error=>{readyError=error;throw error;});
    return v;
  }
  const flush = () => writeQueue;
  let doctorListPromise = null, doctorList = [];
  const loadDoctors = () => {
    if (!doctorListPromise) {
      doctorListPromise = (async () => {
        const response = await expect(await api('/api/auth/doctors'));
        const body = await response.json();
        doctorList = Array.isArray(body.doctors) ? body.doctors.filter(doctor => doctor && typeof doctor.name === 'string' && doctor.name.trim()) : [];
        return doctorList;
      })().catch(error => { doctorListPromise = null; throw error; });
    }
    return doctorListPromise;
  };
  const doctorOptions = selected => {
    const choices = doctorList.map(doctor => doctor.name.trim());
    const current = String(selected || '').trim();
    if (current && !choices.includes(current)) choices.unshift(current);
    return '<option value="">' + (choices.length ? 'Select a doctor…' : 'No active doctors available') + '</option>' +
      choices.map(name => '<option value="' + esc(name) + '"' + (name === current ? ' selected' : '') + '>' + esc(name) + '</option>').join('');
  };
  async function verifyDataSession(){
    if(!sessionPromise)sessionPromise=(async()=>{
      if(!w.NKAuth)throw new Error('Authentication service is unavailable.');
      const session=await w.NKAuth.verifySession();if(session.state!=='valid')throw new Error('Your authenticated session could not be verified.');
      return w.NKAuth.getCurrentUser()||{};
    })().catch(error=>{sessionPromise=null;throw error;});
    return sessionPromise;
  }
  async function fetchCollection(k){
    const user=await verifyDataSession(),allowed={patients:'op_registration.view',covers:'op_registration.view',assess:'initial_assessment.view',mse:'mse.view',tickets:'op_registration.view',adm:'inpatient_care.view',beds:'inpatient_care.view',log:'inpatient_care.view'};
    if(user.role!=='ADMIN'&&!(user.permissions||[]).includes(allowed[k])){memory[k]=empty(k);baseline[k]=clone(memory[k]);return;}
    const items=[];
    for(let page=1;;page++){const response=await expect(await api('/api/data/'+ENDPOINT[k]+'?page='+page+'&limit=200'));const body=await response.json(),batch=body.items||[];items.push(...batch);if(batch.length<200)break;}
    if(k!==K.beds)items.forEach((row,index)=>{if(!row[ID_FIELD[k]]){const key=row.patientId||row.fileNumber||('row-'+index);row[ID_FIELD[k]]='LEGACY-'+String(key).replace(/[^a-zA-Z0-9_-]/g,'-');}});
    memory[k]=k===K.beds?Object.fromEntries(items.map(({id,...rest})=>[id,rest])):items;baseline[k]=clone(memory[k]);delete collectionErrors[k];
  }
  function loadCollections(keys){
    return (async()=>{
      await verifyDataSession();
      const unique=[...new Set(keys)].filter(k=>ENDPOINT[k]);
      const pending=unique.map(k=>{
        if(Object.prototype.hasOwnProperty.call(memory,k)&&!collectionErrors[k])return Promise.resolve({key:k});
        if(!collectionLoads[k])collectionLoads[k]=fetchCollection(k).catch(error=>{collectionErrors[k]=error;throw error;}).finally(()=>{delete collectionLoads[k];});
        return collectionLoads[k].then(()=>({key:k}),error=>({key:k,error:error}));
      });
      const results=await Promise.all(pending),failed=results.filter(item=>item.error);
      if(failed.length)throw new Error('Could not load hospital data: '+failed.map(item=>ENDPOINT[item.key]).join(', ')+'. '+(failed[0].error&&failed[0].error.message||''));
      return true;
    })();
  }
  const reportPage=document.body&&document.body.classList.contains('page-records');
  const ready=loadCollections(reportPage?[]:Object.keys(ENDPOINT)).catch(error=>{readyError=error;throw error;});
  /* The report UI loads a compact server-side patient page and one selected report on demand. */
  const loadAll=()=>loadCollections(Object.keys(ENDPOINT));
  const saveFile = async (file, ownerType, ownerId, category, patientId) => { const form=new FormData();form.append('file',file);form.append('ownerType',ownerType);form.append('ownerId',ownerId);if(category)form.append('category',category);if(patientId)form.append('patientId',patientId);const r=await expect(await api('/api/patient-documents',{method:'POST',body:form}));return r.json(); };
  const getFile = async id => { if(!id)return null;const r=await expect(await api('/api/patient-documents/'+encodeURIComponent(id)));return {blob:await r.blob(),name:r.headers.get('X-File-Name')||''}; };
  const updateFileMetadata = async (id,name) => { if(!id)return;const r=await expect(await api('/api/patient-documents/'+encodeURIComponent(id),{method:'PATCH',body:JSON.stringify({name:name})}));return r.json(); };
  const deleteFile = async id => { if(!id)return;await expect(await api('/api/patient-documents/'+encodeURIComponent(id),{method:'DELETE'})); };
  const listFiles = async (ownerId, ownerType) => { const query=new URLSearchParams();if(ownerId)query.set('ownerId',ownerId);if(ownerType)query.set('ownerType',ownerType);const suffix=query.toString();const r=await expect(await api('/api/patient-documents'+(suffix?'?'+suffix:'')));const body=await r.json();return body.items||[]; };
  const deleteFiles = async ids => { for(const id of new Set((ids||[]).filter(Boolean)))await deleteFile(id); };
  function clinicalFields(row){const out={};Object.keys(row||{}).sort().forEach(key=>{if(!['_id','createdAt','updatedAt','createdByUserId','createdByName','createdByRole','updatedByUserId','updatedByName','updatedByRole','editorUserIds','activityLog','editLog','historicalImport','createdBy','updatedBy'].includes(key))out[key]=row[key];});return out;}
  const pad = (n, l) => String(n).padStart(l || 2, '0');
  const dayKey = (d) => { d = d ? new Date(d) : new Date(); return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()); };
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const fmtDT = (iso) => { if (!iso) return '—'; const d = new Date(iso); return isNaN(d) ? '—' : d.toLocaleString('en-IN', { day: '2-digit', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit' }); };
  const fmtD = (iso) => { if (!iso) return '—'; const d = new Date(iso); return isNaN(d) ? '—' : d.toLocaleDateString('en-IN', { day: '2-digit', month: 'short', year: 'numeric' }); };
  const fmtT = (iso) => { if (!iso) return ''; const d = new Date(iso); return isNaN(d) ? '' : d.toLocaleTimeString('en-IN', { hour: '2-digit', minute: '2-digit' }); };
  const nowLocalInput = () => { const d = new Date(); return d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + 'T' + pad(d.getHours()) + ':' + pad(d.getMinutes()); };
  const inputToIso = (v) => { const d = v ? new Date(v) : new Date(); return (isNaN(d) ? new Date() : d).toISOString(); };

  /* ---------- OP tickets ---------- */
  const TICKET_STATUS = ['Waiting', 'In Consultation', 'Completed', 'Admitted', 'Cancelled'];
  const TICKET_CLASS = { 'Waiting': 'tk-w', 'In Consultation': 'tk-c', 'Completed': 'tk-d', 'Admitted': 'tk-a', 'Cancelled': 'tk-x' };

  function createTicket(p) {
    const all = read(K.tickets), day = dayKey(), nowIso = new Date().toISOString();
    const token = all.filter((t) => t.day === day).reduce((m, t) => Math.max(m, t.token || 0), 0) + 1;
    const t = {
      id: 'OPT-' + day.replace(/-/g, '') + '-' + pad(token, 3), token: token, day: day,
      patientId: p.patientId, patientName: p.patientName || '', dept: p.departmentDoctor || '',
      status: 'Waiting', createdAt: nowIso, log: [{ status: 'Waiting', at: nowIso }]
    };
    all.push(t); write(K.tickets, all); return t;
  }
  function setTicketStatus(id, status) {
    const all = read(K.tickets), t = all.find((x) => x.id === id);
    if (!t || t.status === status) return t;
    t.status = status; (t.log = t.log || []).push({ status: status, at: new Date().toISOString() });
    write(K.tickets, all); return t;
  }

  /* ---------- Beds: 20 beds in four wards ---------- */
  const WARDS = [
    { id: 'M', name: 'Male Ward', count: 6, sex: 'Male' },
    { id: 'F', name: 'Female Ward', count: 6, sex: 'Female' },
    { id: 'O', name: 'Observation', count: 4, sex: '' },
    { id: 'D', name: 'De-addiction', count: 4, sex: '' }
  ];
  const BEDS = [];
  WARDS.forEach((wd) => { for (let i = 1; i <= wd.count; i++) BEDS.push({ id: wd.id + '-' + pad(i), ward: wd.name, wardId: wd.id, sex: wd.sex }); });

  const activeAdmissions = () => read(K.adm).filter((a) => !a.dischargedAt);
  const activeAdmissionOf = (patientId) => activeAdmissions().find((a) => a.patientId === patientId);
  function bedInfo(bedId) {
    const adm = activeAdmissions().find((a) => a.bedId === bedId);
    if (adm) return { state: 'occupied', adm: adm };
    const b = read(K.beds)[bedId];
    if (b && b.state) return Object.assign({}, b);
    return { state: 'vacant' };
  }
  function setBed(bedId, obj) { const m = read(K.beds); m[bedId] = obj || { state: 'vacant', since: new Date().toISOString() }; write(K.beds, m); }
  function logEvent(type, bedId, p, note) {
    const l = read(K.log);
    l.push({ at: new Date().toISOString(), type: type, bedId: bedId, patientId: p && p.patientId || '', name: p && (p.patientName || p.name) || '', note: note || '' });
    write(K.log, l.slice(-300));
  }
  function patientById(id) { return read(K.patients).find((p) => p.patientId === id); }

  function allocate(o) {
    const p = patientById(o.patientId); if (!p) throw new Error('Patient not found');
    if (activeAdmissionOf(o.patientId)) throw new Error('This patient is already admitted.');
    if (bedInfo(o.bedId).state === 'occupied') throw new Error('Bed is already occupied.');
    const adm = {
      id: 'ADM-' + Date.now().toString().slice(-9), patientId: o.patientId, patientName: p.patientName, bedId: o.bedId,
      admittedAt: o.at || new Date().toISOString(), doctor: o.doctor || '', type: o.type || 'Voluntary', reason: o.reason || '',
      guardianContact: o.guardianContact || '', notes: o.notes || '', transfers: []
    };
    const all = read(K.adm); all.push(adm); write(K.adm, all);
    setBed(o.bedId, null);
    logEvent('Admitted', o.bedId, p, adm.type + (adm.reason ? ' · ' + adm.reason : ''));
    // OP ticket moves on to "Admitted" once a bed is allocated.
    const tk = read(K.tickets).filter((t) => t.patientId === o.patientId && t.status !== 'Cancelled' && t.status !== 'Admitted').pop();
    if (tk) setTicketStatus(tk.id, 'Admitted');
    return adm;
  }
  function transfer(admId, newBedId, reason) {
    const all = read(K.adm), a = all.find((x) => x.id === admId); if (!a) throw new Error('Admission not found');
    if (bedInfo(newBedId).state !== 'vacant') throw new Error('Target bed is not vacant.');
    const old = a.bedId; a.transfers.push({ from: old, to: newBedId, at: new Date().toISOString(), reason: reason || '' }); a.bedId = newBedId;
    write(K.adm, all); setBed(old, { state: 'cleaning', since: new Date().toISOString() }); setBed(newBedId, null);
    logEvent('Transferred', newBedId, { patientId: a.patientId, name: a.patientName }, old + ' → ' + newBedId + (reason ? ' · ' + reason : ''));
    return a;
  }
  function discharge(admId, o) {
    const all = read(K.adm), a = all.find((x) => x.id === admId); if (!a) throw new Error('Admission not found');
    a.dischargedAt = o.at || new Date().toISOString(); a.dischargeType = o.type || 'Routine'; a.dischargeSummary = o.summary || ''; a.followUp = o.followUp || '';
    write(K.adm, all); setBed(a.bedId, { state: 'cleaning', since: new Date().toISOString() });
    logEvent('Discharged', a.bedId, { patientId: a.patientId, name: a.patientName }, a.dischargeType);
    return a;
  }
  function reserve(bedId, o) {
    if (bedInfo(bedId).state !== 'vacant') throw new Error('Only a vacant bed can be reserved.');
    setBed(bedId, { state: 'reserved', patientId: o.patientId || '', name: o.name || '', note: o.note || '', since: new Date().toISOString() });
    logEvent('Reserved', bedId, { patientId: o.patientId, name: o.name }, o.note);
  }
  function setBedState(bedId, state, note) {
    if (state === 'vacant') { setBed(bedId, null); logEvent('Bed ready', bedId, null, note); return; }
    setBed(bedId, { state: state, note: note || '', since: new Date().toISOString() });
    logEvent(state === 'maintenance' ? 'Blocked for maintenance' : state === 'cleaning' ? 'Sent for cleaning' : 'Updated', bedId, null, note);
  }

  w.NK = {
    K: K, read: read, write: write, ready: ready, loadAll: loadAll, flush: flush, esc: esc, dayKey: dayKey, fmtDT: fmtDT, fmtD: fmtD, fmtT: fmtT, nowLocalInput: nowLocalInput, inputToIso: inputToIso,
    saveFile: saveFile, getFile: getFile, updateFileMetadata:updateFileMetadata, deleteFile: deleteFile, listFiles: listFiles, deleteFiles: deleteFiles,
    loadDoctors: loadDoctors, doctorOptions: doctorOptions,
    TICKET_STATUS: TICKET_STATUS, TICKET_CLASS: TICKET_CLASS, createTicket: createTicket, setTicketStatus: setTicketStatus,
    WARDS: WARDS, BEDS: BEDS, activeAdmissions: activeAdmissions, activeAdmissionOf: activeAdmissionOf, bedInfo: bedInfo, patientById: patientById,
    allocate: allocate, transfer: transfer, discharge: discharge, reserve: reserve, setBedState: setBedState
  };
  w.addEventListener('unhandledrejection',function(event){if(!readyError)return;const notice=document.createElement('div');notice.setAttribute('role','alert');notice.style.cssText='position:fixed;z-index:99999;left:16px;right:16px;bottom:16px;padding:14px 18px;background:#8b1e2d;color:#fff;border-radius:10px;font:14px system-ui;box-shadow:0 8px 28px #0003';notice.textContent='Changes were not saved to the hospital server. '+(event.reason&&event.reason.message||'Reconnect and retry.');document.body.appendChild(notice);});
  /* Keep the shared sidebar's selected state aligned with the current page and inpatient anchor. */
  const currentPage = location.pathname.split('/').pop() || 'index.html';
  const pageLinks = [...document.querySelectorAll('.side a[href]')].filter(a => a.getAttribute('href').split('#')[0] === currentPage);
  if (pageLinks.length) {
    const hashMatch = pageLinks.find(a => a.getAttribute('href').split('#')[1] === location.hash.slice(1));
    (hashMatch || pageLinks[0]).classList.add('on');
  }
  w.NK.deletePatient = async function (patientId) {
    const patient = read(K.patients).find(p => p.patientId === patientId);
    if (!patient) return false;
    await flush();
    await expect(await api('/api/data/patients/' + encodeURIComponent(patientId), { method: 'DELETE' }));
    const linkedKeys=[K.patients,K.covers,K.assess,K.mse,K.tickets,K.adm,K.log];
    linkedKeys.forEach(key=>{const rows=read(key).filter(row=>row.patientId!==patientId&&!(key===K.covers&&!row.patientId&&patient.fileNumber&&row.fileNumber===patient.fileNumber));memory[key]=rows;baseline[key]=clone(rows);});
    const beds=read(K.beds);Object.keys(beds).forEach(id=>{if(beds[id]&&beds[id].patientId===patientId)delete beds[id];});memory[K.beds]=beds;baseline[K.beds]=clone(beds);
    return true;
  };
  // Legacy browser data is intentionally retained for explicit migration.
})(window);

/* ---------- Editing with audit trail (who changed it, and when) ---------- */
(function (w) {
  'use strict';
  const NK = w.NK, esc = NK.esc, K = NK.K;
  const DEFAULT_EDITOR = 'Authenticated user';
  NK.getEditor = () => (w.NKAuth && w.NKAuth.getCurrentUser() && w.NKAuth.getCurrentUser().name) || DEFAULT_EDITOR;
  NK.setEditor = () => {};
  NK.nkey = (s) => (s || '').trim().toLowerCase().replace(/\s+/g, ' ');

  /* Field definitions: k = stored key, l = label, t = input type, o = options, full = full row, req = required */
  const SEX = ['Male', 'Female', 'Others'], YN = ['Yes', 'No'];
  const BG = ['A+', 'A-', 'B+', 'B-', 'AB+', 'AB-', 'O+', 'O-', 'Unknown'];
  const TA = (k, l) => ({ k: k, l: l, t: 'textarea', full: true });
  NK.FIELDS = {
    patient: [
      { k: 'patientName', l: 'Patient official name', req: true, full: true },
      { k: 'address', l: 'Address', t: 'textarea', full: true },
      { k: 'pin', l: 'PIN' }, { k: 'mobile', l: 'Mobile / telephone', t: 'tel' },
      { k: 'sex', l: 'Sex', t: 'select', o: SEX }, { k: 'age', l: 'Age', t: 'number' },
      { k: 'dob', l: 'Date of birth', t: 'date' }, { k: 'fileNumber', l: 'File number' },
      { k: 'guardianName', l: 'Guardian name' }, { k: 'guardianRelation', l: 'Relationship with patient' },
      { k: 'religion', l: 'Religion' }, { k: 'bloodGroup', l: 'Blood group', t: 'select', o: BG },
      { k: 'departmentDoctor', l: 'Dept. / doctor to be consulted', t: 'doctor' },
      { k: 'diabetic', l: 'Diabetic', t: 'select', o: YN },
      { k: 'takingMedicine', l: 'Taking any medicine', t: 'select', o: YN }, { k: 'medicineAllergy', l: 'Medicine allergy' },
      { k: 'bookedEarlier', l: 'Booked earlier', t: 'select', o: YN },
      { k: 'bookingNumber', l: 'Booking number', showIf: ['bookedEarlier', 'Yes'] },
      { k: 'patientSignature', l: 'Name & signature' }, { k: 'registrationDate', l: 'Registration date', t: 'date' }
    ],
    cover: [
      { k: 'fileNumber', l: 'File number' }, { k: 'fileDate', l: 'File date', t: 'date' },
      { k: 'coverPatientName', l: 'Name of patient' }, { k: 'coverAge', l: 'Age', t: 'number' },
      { k: 'coverSex', l: 'Sex', t: 'select', o: SEX }, { k: 'dob', l: 'Date of birth', t: 'date' },
      { k: 'guardianName', l: 'Name of guardian' }, { k: 'guardianRelation', l: 'Relationship with patient' },
      { k: 'religion', l: 'Religion' }, { k: 'bloodGroup', l: 'Blood group', t: 'select', o: BG },
      { k: 'coverPhone', l: 'Phone', t: 'tel' }, { k: 'coverDepartment', l: 'Department' },
      TA('homeAddress', 'Home address')
    ],
    assess: [
      { k: 'patientName', l: 'Patient name', req: true }, { k: 'age', l: 'Age', t: 'number' },
      { k: 'sex', l: 'Sex', t: 'select', o: SEX }, { k: 'assessmentDate', l: 'Assessment date', t: 'date' },
      { k: 'education', l: 'Education' }, { k: 'occupation', l: 'Occupation' }, { k: 'religion', l: 'Religion' },
      { k: 'maritalStatus', l: 'Marital status', t: 'select', o: ['Single', 'Married', 'Widowed', 'Divorced', 'Separated'] },
      { k: 'socialClass', l: 'Social class' }, { k: 'informant', l: 'Informant' }, { k: 'relation', l: 'Relation' }, { k: 'contact', l: 'Contact', t: 'tel' },
      TA('chiefComplaints', 'Chief complaints'), TA('presentIllness', 'History of present illness'), TA('premorbid', 'Premorbid personality'),
      TA('familyHistory', 'Family history'), TA('childhoodHistory', 'Childhood history'), TA('educationOccupationHistory', 'Educational & occupation history'),
      TA('psychiatricHistory', 'Psychiatric history'), TA('medicalHistory', 'Medical history'), TA('physicalCondition', 'Physical condition as on admission'),
      TA('appearance', '1. Appearance'), TA('motorActivity', '2. Motor activity'), TA('speechActivity', '3. Speech activity'), TA('mood', '4. Mood'),
      TA('alertness', '5. Alertness'), TA('thoughts', '6. Thoughts'), TA('perceptions', '7. Perceptions'),
      TA('orientation', 'Orientation'), TA('memory', 'Memory'), TA('mathematicalAbility', 'Simple mathematical operation'), TA('abstractThinking', 'Abstract thinking'), TA('attitude', 'Attitude'),
      TA('physicalExamination', 'Physical examination'), TA('investigations', 'Investigations'),
      { k: 'doctor', l: 'Doctor', t: 'doctor', full: true }
    ]
  };

  /* Medical file cover helpers (shared by Records, Medical Files and the dashboard) */
  NK.FC = ['fileNumber', 'fileDate', 'coverPatientName', 'coverAge', 'coverSex', 'guardianName', 'guardianRelation', 'dob', 'homeAddress', 'religion', 'bloodGroup', 'coverPhone', 'coverDepartment'];
  NK.coversFor = (p, all) => (all || NK.read(K.covers)).filter((c) => c.patientId === p.patientId || (!c.patientId && p.fileNumber && c.fileNumber === p.fileNumber));
  NK.fileOf = (p) => {
    const cs = NK.coversFor(p), c = cs[cs.length - 1] || null, file = {};
    NK.FC.forEach((f) => { file[f] = c && c[f] != null ? c[f] : (p[f] || ''); });
    return { file: file, cover: c };
  };
  NK.sameAssessment = (a, b) => a.assessmentId || b.assessmentId ? a.assessmentId === b.assessmentId : (!!a.patientId && a.patientId === b.patientId && a.savedAt === b.savedAt);

  /* Write an edit: updates the record, stamps who/when and appends to its change history. */
  NK.applyEdit = (key, finder, vals, meta, create) => {
    const all = NK.read(key); let rec = finder(all);
    if (!rec) { if (!create) throw new Error('Record not found'); rec = Object.assign({}, create); all.push(rec); }
    Object.keys(vals).forEach((k) => { rec[k] = vals[k]; });
    rec.updatedAt = meta.at;
    NK.write(key, all); return rec;
  };
  /* When a patient is renamed, keep tickets, admissions, assessments and file covers linked to them. */
  NK.renameLinks = (pid, oldName, newName) => {
    const fix = (key, test, fn) => { const all = NK.read(key); let hit = false; all.forEach((x) => { if (test(x)) { fn(x); hit = true; } }); if (hit) NK.write(key, all); };
    fix(K.tickets, (t) => t.patientId === pid, (t) => { t.patientName = newName; });
    fix(K.adm, (a) => a.patientId === pid, (a) => { a.patientName = newName; });
    fix(K.log, (l) => l.patientId === pid, (l) => { l.name = newName; });
    fix(K.assess, (a) => a.patientId === pid, (a) => { a.patientName = newName; });
    const patient = NK.read(K.patients).find(p => p.patientId === pid);
    fix(K.covers, (c) => c.patientId === pid || (!c.patientId && patient && patient.fileNumber && c.fileNumber === patient.fileNumber), (c) => { c.patientId = pid; c.patientName = newName; c.coverPatientName = c.coverPatientName || newName; });
    const beds = NK.read(K.beds); let bh = false;
    Object.keys(beds).forEach((b) => { if (beds[b] && beds[b].patientId === pid) { beds[b].name = newName; bh = true; } });
    if (bh) NK.write(K.beds, beds);
  };

  /* ---- "Last edited" display ---- */
  const clip = (v) => { v = (v == null || v === '') ? '—' : String(v); return v.length > 90 ? v.slice(0, 90) + '…' : v; };
  NK.latestEdit = (recs) => recs.filter((r) => r && r.updatedAt).sort((a, b) => (b.updatedAt < a.updatedAt ? -1 : 1))[0] || null;
  NK.editedLine = (rec) => rec && rec.updatedAt ? 'Last edited ' + NK.fmtDT(rec.updatedAt) + ((rec.updatedByName || rec.updatedBy) ? ' by ' + (rec.updatedByName || rec.updatedBy) : '') : '';
  NK.editedHTML = (rec) => {
    if (!rec || !rec.updatedAt) return '';
    const log = (rec.activityLog || []).slice().reverse();
    const hist = log.length ? '<details><summary>Activity history (' + log.length + ')</summary><ul>' + log.map((e) => { const fields=Array.isArray(e.changedFields)?e.changedFields.map((key)=>{const definition=Object.values(NK.FIELDS||{}).flat().find((field)=>field.k===key);return definition?definition.l:key.replace(/([a-z])([A-Z])/g,'$1 $2').replace(/^./,c=>c.toUpperCase());}):[];const action=(e.action||'updated')==='updated'&&fields.length?'updated '+fields.join(', '):(e.action||'updated');return '<li><b>' + esc(NK.fmtDT(e.at)) + '</b> · ' + esc(e.name || 'Historical record') + ' — ' + esc(action) + '</li>';}).join('') + '</ul></details>' : '';
    const editor = rec.updatedByName || rec.updatedBy;
    return '<div class="nke-last"><span class="nke-when">✎ Last edited <b>' + esc(NK.fmtDT(rec.updatedAt)) + '</b>' + (editor ? ' by <b>' + esc(editor) + '</b>' : '') + '</span>' + hist + '</div>';
  };  NK.editBtn = (kind, extra) => { const permission={patient:'op_registration.edit',cover:'op_registration.edit',assess:'initial_assessment.edit',mse:'mse.edit'}[kind]||'reports.edit',allowed=!w.NKAuth||w.NKAuth.hasPermission(permission);return '<button type="button" class="nke-btn" data-edit="' + kind + '" data-permission-required="'+permission+'"'+(allowed?'':' hidden')+(extra || '')+' aria-label="Edit">✎ Edit</button>'; };

  /* ---- Edit dialog ---- */
  NK.openEdit = (cfg) => {
    const fields = cfg.fields, vals = cfg.values || {}, lock = cfg.lockKeys || [];
    const opener = cfg.opener || document.activeElement;
    const ctl = (f) => {
      const id = 'nke_' + f.k, v = vals[f.k] == null ? '' : String(vals[f.k]);
      const ro = lock.indexOf(f.k) > -1, at = ' id="' + id + '" name="' + f.k + '"' + (f.req ? ' required' : '') + (ro ? ' readonly' : '');
      if (f.t === 'textarea') return '<textarea' + at + ' rows="3">' + esc(v) + '</textarea>';
      if (f.t === 'doctor') return '<select' + at + '>' + NK.doctorOptions(v) + '</select>';
      if (f.t === 'select') { const o = f.o.slice(); if (v && o.indexOf(v) < 0) o.push(v); return '<select' + at + '><option value="">Select</option>' + o.map((x) => '<option' + (x === v ? ' selected' : '') + '>' + esc(x) + '</option>').join('') + '</select>'; }
      return '<input' + at + ' type="' + (f.t || 'text') + '"' + (f.t === 'number' ? ' min="0" max="130"' : '') + ' value="' + esc(v) + '">';
    };
    const back = document.createElement('div'); back.className = 'nke-back';
    back.innerHTML = '<form class="nke" role="dialog" aria-modal="true" aria-labelledby="nkeT"><header><div><h2 id="nkeT">' + esc(cfg.title) + '</h2>' + (cfg.sub ? '<p>' + esc(cfg.sub) + '</p>' : '') + '</div><button type="button" class="nke-x" aria-label="Close">×</button></header>' +
      '<div class="nke-body"><div class="nke-grid">' + fields.map((f) => '<div class="nke-f' + (f.full ? ' full' : '') + '" data-k="' + f.k + '"><label for="nke_' + f.k + '">' + esc(f.l) + (f.req ? ' <span class="req">*</span>' : '') + '</label>' + ctl(f) + (lock.indexOf(f.k) > -1 ? '<small>Linked field — change the name from the patient registration.</small>' : '') + '</div>').join('') + '</div>' +
      '<div class="nke-audit"><h3>Record this change</h3><div class="nke-grid"><div class="nke-f"><label for="nke__by">Signed in as</label><input id="nke__by" name="__by" readonly value="' + esc(NK.getEditor()) + '"></div><div class="nke-f"><label for="nke__why">Reason for change (optional)</label><input id="nke__why" name="__why" placeholder="e.g. phone number corrected"></div></div><p class="nke-note">The authenticated server session records who made this change and when.</p></div></div>' +
      '<footer><span class="nke-err" role="alert"></span><button type="button" class="nke-cancel">Cancel</button><button type="submit" class="nke-save">Save changes</button></footer></form>';
    document.body.appendChild(back); document.documentElement.classList.add('nke-lock');
    const form = back.querySelector('form'), err = back.querySelector('.nke-err');
    const close = () => { document.removeEventListener('keydown', onKey, true); back.remove(); document.documentElement.classList.remove('nke-lock'); if (opener && opener.focus && document.contains(opener)) opener.focus(); };
    const syncShow = () => fields.forEach((f) => { if (!f.showIf) return; const par = form.elements[f.showIf[0]], on = par && par.value === f.showIf[1]; const box = form.querySelector('[data-k="' + f.k + '"]'); box.hidden = !on; box.classList.toggle('full', on); });
    function onKey(e) {
      if (e.key === 'Escape') { e.stopPropagation(); close(); return; }
      if (e.key === 'Tab') { const f = [...form.querySelectorAll('input,select,textarea,button')].filter((x) => !x.readOnly && !x.closest('[hidden]') && !x.disabled); if (!f.length) return; const first = f[0], last = f[f.length - 1]; if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); } else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); } }
    }
    document.addEventListener('keydown', onKey, true);
    form.addEventListener('change', syncShow); syncShow();
    back.querySelector('.nke-x').addEventListener('click', close); back.querySelector('.nke-cancel').addEventListener('click', close);
    form.addEventListener('submit', async (e) => {
      e.preventDefault(); err.textContent = '';
      const by = NK.getEditor();
      const out = {}, changes = [];
      fields.forEach((f) => {
        const box = form.querySelector('[data-k="' + f.k + '"]'); let nv = box.hidden ? '' : form.elements[f.k].value.trim();
        const ov = vals[f.k] == null ? '' : String(vals[f.k]);
        out[f.k] = nv; if (nv !== ov.trim()) changes.push({ k: f.k, label: f.l, from: ov, to: nv });
      });
      if (!changes.length) { err.textContent = 'Nothing was changed.'; return; }
      const submitButton=e.submitter||form.querySelector('button[type="submit"]');if(submitButton&&submitButton.disabled)return;if(submitButton)submitButton.disabled=true;
      const meta = { at: new Date().toISOString(), by: by, why: form.elements.__why.value.trim(), changes: changes };
      try { cfg.onSave(out, meta); await NK.flush(); } catch (ex) { if(submitButton)submitButton.disabled=false;err.textContent = 'Could not save to the hospital server: ' + (ex && ex.message || 'Reconnect and try again.'); return; }
      close(); if (cfg.onDone) cfg.onDone(meta);
    });
    const first = form.querySelector('.nke-grid input:not([readonly]),.nke-grid select,.nke-grid textarea'); if (first) first.focus();
  };
})(window);


/* ---------- Top-bar patient search (type a name / ID / mobile → matching patients) ---------- */
(function (w) {
  'use strict';
  const NK = w.NK, esc = NK.esc;
  const st = document.createElement('style');
  st.textContent = '.nk-sr{position:fixed;z-index:60;background:var(--card,#fff);border:1px solid var(--line,#dfe6f1);border-radius:12px;box-shadow:0 12px 30px rgba(15,30,60,.18);max-height:320px;overflow:auto;min-width:260px}' +
    '.nk-sr button{display:block;width:100%;text-align:left;background:none;border:0;border-bottom:1px solid var(--line,#eef2f8);padding:9px 14px;font:inherit;font-size:13px;color:var(--tx,#14213d);cursor:pointer}' +
    '.nk-sr button:last-child{border-bottom:0}.nk-sr button:hover,.nk-sr button:focus{background:rgba(37,99,235,.08);outline:0}.nk-sr small{display:block;color:var(--mu,#667085);font-size:11.5px}.nk-sr p{margin:0;padding:12px 14px;font-size:13px;color:var(--mu,#667085)}';
  document.head.appendChild(st);
  /* onPick(patient) is called when selected; default opens an in-page patient summary. */
  NK.attachSearch = function (input, onPick) {
    if (!input) return;
    const box = document.createElement('div'); box.className = 'nk-sr'; box.hidden = true; document.body.appendChild(box);
    onPick = onPick || showPatientSummary;
    let hits = [], requestNumber = 0, debounceTimer = 0;
    function place() { const r = input.getBoundingClientRect(); box.style.left = r.left + 'px'; box.style.top = (r.bottom + 6) + 'px'; box.style.width = Math.max(r.width, 260) + 'px'; }
    async function render() {
      const q = input.value.trim(), current = ++requestNumber;
      if (!q) { box.hidden = true; return; }
      box.innerHTML='<p>Searching hospital records…</p>';place();box.hidden=false;
      try{const response=await expect(await api('/api/data/patients?q='+encodeURIComponent(q)+'&page=1&limit=12'));const result=await response.json();if(current!==requestNumber)return;hits=result.items||[];box.innerHTML=hits.length?hits.map((p,i)=>'<button type="button" data-i="'+i+'">'+esc(p.patientName||'Unnamed patient')+'<small>'+esc(p.patientId)+(p.fileNumber?' · File '+esc(p.fileNumber):'')+(p.age?' · '+esc(p.age)+' yrs':'')+(p.sex?' · '+esc(p.sex):'')+'</small></button>').join(''):'<p>No patient found for “'+esc(q)+'”.</p>';place();}catch(error){if(current===requestNumber){hits=[];box.innerHTML='<p>Patient search is unavailable from the hospital server.</p>';place();}}
    }
    function pick(i) { const p = hits[i]; if (!p) return; box.hidden = true; input.value = p.patientName || ''; onPick(p); }
    input.addEventListener('input', () => { clearTimeout(debounceTimer); debounceTimer=setTimeout(render,180); });
    input.addEventListener('focus', render);
    input.addEventListener('keydown', async (e) => { if (e.key === 'Enter') { e.preventDefault(); if(!hits.length)await render();pick(0); } else if (e.key === 'Escape') box.hidden = true; });
    box.addEventListener('mousedown', (e) => { const b = e.target.closest('button[data-i]'); if (b) { e.preventDefault(); pick(+b.dataset.i); } });
    document.addEventListener('click', (e) => { if (e.target !== input && !box.contains(e.target)) box.hidden = true; });
    w.addEventListener('resize', () => { if (!box.hidden) place(); });
  };
  function showPatientSummary(patient){
    let overlay=document.getElementById('nk-search-patient-summary');if(!overlay){overlay=document.createElement('div');overlay.id='nk-search-patient-summary';overlay.style.cssText='position:fixed;inset:0;z-index:90;background:rgba(8,15,30,.58);display:grid;place-items:center;padding:20px';document.body.appendChild(overlay);}
    const row=(label,value)=>'<div style="padding:10px 0;border-bottom:1px solid var(--line,#dfe6f1)"><small style="display:block;color:var(--mu,#667085)">'+label+'</small><b>'+esc(value||'—')+'</b></div>';
    overlay.innerHTML='<section role="dialog" aria-modal="true" aria-labelledby="nk-search-summary-title" style="width:min(480px,100%);max-height:90vh;overflow:auto;background:var(--card,#fff);color:var(--tx,#14213d);border:1px solid var(--line,#dfe6f1);border-radius:16px;padding:22px;box-shadow:0 20px 60px rgba(0,0,0,.25)"><div style="display:flex;justify-content:space-between;align-items:start;gap:12px"><h2 id="nk-search-summary-title" style="margin:0 0 10px">'+esc(patient.patientName||'Patient details')+'</h2><button type="button" data-close aria-label="Close" style="font-size:22px;background:none;color:inherit;border:0;cursor:pointer">×</button></div>'+row('Patient ID',patient.patientId)+row('File Number',patient.fileNumber)+row('Age / Gender',[patient.age,patient.sex].filter(Boolean).join(' / '))+row('Mobile',patient.mobile)+row('Registration Date',patient.registrationDate||'—')+'<p style="display:flex;justify-content:flex-end;margin:18px 0 0"><a href="records.html?id='+encodeURIComponent(patient.patientId)+'" style="color:var(--pr,#2563eb);font-weight:600">Open full patient report →</a></p></section>';
    const close=()=>overlay.remove();overlay.querySelector('[data-close]').addEventListener('click',close);overlay.addEventListener('click',event=>{if(event.target===overlay)close();});const escape=event=>{if(event.key==='Escape'){close();document.removeEventListener('keydown',escape);}};document.addEventListener('keydown',escape);
  }
})(window);


/* ---------- Printable OP ticket ---------- */
(function (w) {
  'use strict';
  const NK = w.NK, esc = NK.esc;
  const printStyle = document.createElement('style');
  printStyle.textContent = '#nkPrint{display:none}@media print{body.nk-printing>*:not(#nkPrint){display:none!important}body.nk-printing #nkPrint{display:block!important}}';
  document.head.appendChild(printStyle);

  /* Printable OP ticket (hides everything else while printing) */
  NK.printTicket = function (t, p) {
    p = p || NK.patientById(t.patientId) || {};
    let box = document.getElementById('nkPrint');
    if (!box) { box = document.createElement('div'); box.id = 'nkPrint'; document.body.appendChild(box); }
    const row = (l, v) => '<tr><td style="padding:6px 0;color:#555;width:42%">' + l + '</td><td style="padding:6px 0;font-weight:600">' + esc(v || '—') + '</td></tr>';
    box.innerHTML = '<div style="max-width:560px;margin:20px auto;border:2px dashed #555;border-radius:14px;padding:22px;font-family:Arial,sans-serif;color:#111">' +
      '<div style="text-align:center;border-bottom:1px solid #999;padding-bottom:10px;margin-bottom:12px"><b style="font-size:20px;letter-spacing:.08em">NAKKADA MISSION HOSPITAL</b><br><small>Neuro Psychiatric Centre · OP Ticket</small></div>' +
      '<div style="text-align:center;margin:8px 0 14px"><small style="letter-spacing:.12em">TOKEN</small><div style="font-size:52px;font-weight:800;line-height:1">' + esc(t.token) + '</div></div>' +
      '<table style="width:100%;border-collapse:collapse;font-size:14px">' + row('OP Ticket No.', t.id) + row('Patient', t.patientName) + row('Patient ID', t.patientId) + row('Age / Sex', [p.age, p.sex].filter(Boolean).join(' / ')) + row('Mobile', p.mobile) + row('Department / Doctor', t.dept) + row('Issued', NK.fmtDT(t.createdAt)) + row('Status', t.status) + '</table>' +
      '<p style="margin:16px 0 0;font-size:11px;color:#555;text-align:center">Please keep this ticket with you and show it at the consultation room.</p></div>';
    document.body.classList.add('nk-printing');
    w.print();
    setTimeout(() => document.body.classList.remove('nk-printing'), 500);
  };
})(window);
