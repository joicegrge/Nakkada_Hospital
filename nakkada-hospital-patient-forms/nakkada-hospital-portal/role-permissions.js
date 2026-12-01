(function () {
  'use strict';

  var groups = [
    { title: 'Dashboard', permissions: [['dashboard.view', 'View Dashboard'], ['dashboard.statistics', 'View Statistics']] },
    { title: 'OP Registration', permissions: [['op_registration.view', 'View'], ['op_registration.create', 'Create'], ['op_registration.edit', 'Edit'], ['op_registration.delete', 'Delete']] },
    { title: 'Initial Assessment', permissions: [['initial_assessment.view', 'View'], ['initial_assessment.create', 'Create'], ['initial_assessment.edit', 'Edit'], ['initial_assessment.delete', 'Delete']] },
    { title: 'MSE Examination', permissions: [['mse.view', 'View'], ['mse.create', 'Create'], ['mse.edit', 'Edit'], ['mse.delete', 'Delete']] },
    { title: 'Inpatient Care', permissions: [['inpatient_care.view', 'View'], ['inpatient_care.create', 'Create'], ['inpatient_care.edit', 'Edit'], ['inpatient_care.delete', 'Delete']] },
    { title: 'Reports', permissions: [['reports.view', 'View'], ['reports.create', 'Create'], ['reports.edit', 'Edit'], ['reports.delete', 'Delete']] },
    { title: 'Document Management', permissions: [['documents.upload', 'Upload Documents'], ['documents.view', 'View Documents'], ['documents.edit', 'Edit Documents'], ['documents.delete', 'Delete Documents']] },
    { title: 'Administration', permissions: [['administration.manage_users', 'Manage Users'], ['administration.manage_roles', 'Manage Roles & Permissions']] }
  ];
  var tabs = document.getElementById('role-tabs');
  var matrix = document.getElementById('permission-matrix');
  var title = document.getElementById('role-title');
  var note = document.getElementById('role-note');
  var saveButton = document.getElementById('save-permissions');
  var message = document.getElementById('role-message');
  var roles = [];
  var selected = '';

  async function api(path, options) {
    var response = await window.NKAuth.request(path, options || {});
    var result = {};
    try { result = await response.json(); } catch (ignore) {}
    if (!response.ok) throw new Error(result.error || 'The request could not be completed.');
    return result;
  }

  function role() { return roles.find(function (item) { return item.code === selected; }); }
  function selectRole(code) { selected = code; renderTabs(); renderMatrix(); }
  function renderTabs() {
    tabs.replaceChildren();
    roles.forEach(function (item) {
      var button = document.createElement('button');
      button.type = 'button'; button.className = 'nk-role-tab'; button.setAttribute('aria-selected', String(item.code === selected));
      button.textContent = item.displayName;
      button.addEventListener('click', function () { selectRole(item.code); });
      tabs.appendChild(button);
    });
  }

  function renderMatrix() {
    var item = role();
    if (!item) return;
    title.textContent = item.displayName;
    note.textContent = item.editable ? 'Permissions are saved in MongoDB and take effect on the next authorized API request.' : 'Administrator permissions are fixed and always include full access.';
    saveButton.hidden = !item.editable;
    matrix.replaceChildren();
    var enabled = new Set(item.permissions || []);
    groups.forEach(function (group) {
      var section = document.createElement('section'); section.className = 'nk-permission-group';
      var heading = document.createElement('h3'); heading.textContent = group.title; section.appendChild(heading);
      group.permissions.forEach(function (entry) {
        var row = document.createElement('div'); row.className = 'nk-permission-row';
        var label = document.createElement('label');
        var checkbox = document.createElement('input'); checkbox.type = 'checkbox'; checkbox.value = entry[0]; checkbox.checked = enabled.has(entry[0]);
        var isReserved = entry[0].indexOf('administration.') === 0;
        checkbox.disabled = !item.editable || isReserved;
        label.append(checkbox, document.createTextNode(entry[1])); row.appendChild(label);
        if (isReserved && item.editable) { var fixed = document.createElement('span'); fixed.className = 'nk-role-note'; fixed.textContent = 'ADMIN only'; row.appendChild(fixed); }
        section.appendChild(row);
      });
      matrix.appendChild(section);
    });
    message.textContent = '';
    message.dataset.state = '';
  }

  async function load() {
    try {
      var result = await api('/api/admin/roles');
      roles = Array.isArray(result.roles) ? result.roles : [];
      if (!selected || !roles.some(function (item) { return item.code === selected; })) selected = roles[0] && roles[0].code;
      renderTabs(); renderMatrix();
    } catch (error) {
      title.textContent = 'Roles unavailable';
      note.textContent = error.message;
      saveButton.hidden = true;
    }
  }

  saveButton.addEventListener('click', async function () {
    var item = role();
    if (!item || !item.editable) return;
    var permissions = Array.from(matrix.querySelectorAll('input[type=checkbox]:checked')).map(function (input) { return input.value; });
    saveButton.disabled = true;
    message.textContent = 'Saving permission changes…'; message.dataset.state = '';
    try {
      var result = await api('/api/admin/roles/' + encodeURIComponent(item.code) + '/permissions', { method: 'PUT', body: JSON.stringify({ permissions: permissions }) });
      var idx = roles.findIndex(function (entry) { return entry.code === item.code; });
      if (idx >= 0 && result.role) roles[idx] = result.role;
      renderTabs(); renderMatrix();
      message.textContent = result.message || 'Permission changes saved.'; message.dataset.state = 'success';
    } catch (error) {
      message.textContent = error.message; message.dataset.state = 'error';
    } finally { saveButton.disabled = false; }
  });

  load();
})();
