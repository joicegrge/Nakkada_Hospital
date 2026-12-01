(function () {
  'use strict';

  var roleLabels = { ADMIN: 'Hospital Administrator', DOCTOR: 'Doctor', CLINICAL_DOCUMENTATION_ASSISTANT: 'Clinical Documentation Assistant' };
  var rows = document.getElementById('user-rows');
  var empty = document.getElementById('user-empty');
  var message = document.getElementById('user-message');
  var search = document.getElementById('user-search');
  var roleFilter = document.getElementById('role-filter');
  var statusFilter = document.getElementById('status-filter');
  var dialog = document.getElementById('user-dialog');
  var form = document.getElementById('user-form');
  var editingId = '';
  var searchTimer = 0;
  var currentUsers = [];

  function showMessage(text, state) { message.textContent = text; message.dataset.state = state || ''; }
  function text(value) { return value == null || value === '' ? '—' : String(value); }
  function date(value) { var d = value ? new Date(value) : null; return d && !isNaN(d.getTime()) && d.getFullYear() > 1 ? new Intl.DateTimeFormat(undefined, { dateStyle: 'medium' }).format(d) : '—'; }
  function statusPill(value) { var span = document.createElement('span'); span.className = 'nk-status-pill' + (value === 'ACTIVE' ? '' : ' inactive'); span.textContent = value === 'ACTIVE' ? 'Active' : 'Inactive'; return span; }
  function cell(row, value) { var td = document.createElement('td'); td.textContent = text(value); row.appendChild(td); return td; }

  async function api(path, options) {
    var response = await window.NKAuth.request(path, options || {});
    var result = {};
    try { result = await response.json(); } catch (ignore) {}
    if (!response.ok) throw new Error(result.error || 'The request could not be completed.');
    return result;
  }

  async function loadUsers() {
    showMessage('');
    empty.hidden = false;
    empty.textContent = 'Loading users…';
    rows.replaceChildren();
    var params = new URLSearchParams();
    if (search.value.trim()) params.set('q', search.value.trim());
    if (roleFilter.value) params.set('role', roleFilter.value);
    if (statusFilter.value) params.set('status', statusFilter.value);
    try {
      var result = await api('/api/admin/users?' + params.toString());
      currentUsers = Array.isArray(result.users) ? result.users : [];
      renderUsers(currentUsers);
    } catch (error) {
      empty.textContent = 'Could not load hospital users.';
      showMessage(error.message, 'error');
    }
  }

  function renderUsers(users) {
    rows.replaceChildren();
    empty.hidden = users.length > 0;
    empty.textContent = users.length ? '' : 'No users match these filters.';
    users.forEach(function (user) {
      var row = document.createElement('tr');
      cell(row, user.name); cell(row, user.email); cell(row, user.employeeId); cell(row, user.designation); cell(row, user.department); cell(row, roleLabels[user.role] || user.role);
      var statusCell = document.createElement('td'); statusCell.appendChild(statusPill(user.status)); row.appendChild(statusCell);
      cell(row, date(user.createdAt));
      var actionCell = document.createElement('td'); actionCell.className = 'nk-admin-actions';
      actionCell.appendChild(actionButton('View', 'view', user));
      actionCell.appendChild(actionButton('Edit', 'edit', user));
      var statusAction = actionButton(user.status === 'ACTIVE' ? 'Deactivate' : 'Activate', 'status', user);
      statusAction.classList.add('nk-admin-danger');
      if (window.NKAuth.getCurrentUser() && window.NKAuth.getCurrentUser().id === user.id) statusAction.disabled = true;
      actionCell.appendChild(statusAction);
      actionCell.appendChild(actionButton('Reset password', 'reset', user));
      row.appendChild(actionCell); rows.appendChild(row);
    });
  }

  function actionButton(label, action, user) {
    var button = document.createElement('button');
    button.type = 'button'; button.className = 'nk-admin-action'; button.textContent = label;
    button.dataset.action = action; button.dataset.userId = user.id;
    button.addEventListener('click', function () { handleAction(action, user); });
    return button;
  }

  function setField(id, value) { document.getElementById(id).value = value || ''; }
  function openCreate() {
    editingId = '';
    form.reset();
    document.getElementById('dialog-title').textContent = 'Add User';
    document.getElementById('save-user').textContent = 'Create User';
    document.getElementById('user-status-field').hidden = false;
    document.getElementById('password-field').hidden = false;
    document.getElementById('user-password').required = true;
    document.getElementById('user-role').disabled = false;
    document.getElementById('dialog-message').textContent = 'The initial password is hashed before storage.';
    dialog.showModal();
  }

  function openEdit(user) {
    editingId = user.id;
    form.reset();
    document.getElementById('dialog-title').textContent = 'Edit User';
    document.getElementById('save-user').textContent = 'Save Changes';
    document.getElementById('user-status-field').hidden = true;
    document.getElementById('password-field').hidden = true;
    document.getElementById('user-password').required = false;
    setField('user-name', user.name); setField('user-email', user.email); setField('user-employee', user.employeeId);
    setField('user-phone', user.phoneNumber); setField('user-designation', user.designation); setField('user-department', user.department); setField('user-role', user.role);
    var ownAccount = window.NKAuth.getCurrentUser() && window.NKAuth.getCurrentUser().id === user.id;
    document.getElementById('user-role').disabled = !!ownAccount;
    document.getElementById('dialog-message').textContent = ownAccount ? 'Your own role is protected.' : '';
    dialog.showModal();
  }

  async function viewUser(user) {
    try {
      var result = await api('/api/admin/users/' + encodeURIComponent(user.id));
      var record = result.user;
      var details = document.getElementById('user-details');
      details.replaceChildren();
      [['Full Name', record.name], ['Email', record.email], ['Employee ID', record.employeeId], ['Phone Number', record.phoneNumber], ['Designation', record.designation], ['Department', record.department], ['Role', roleLabels[record.role] || record.role], ['Account Status', record.status], ['Created Date', date(record.createdAt)]].forEach(function (item) {
        var wrapper = document.createElement('div'); wrapper.className = 'nk-admin-form-field';
        var label = document.createElement('label'); label.textContent = item[0];
        var value = document.createElement('div'); value.className = 'nk-profile-value'; value.textContent = text(item[1]);
        wrapper.append(label, value); details.appendChild(wrapper);
      });
      document.getElementById('view-dialog').showModal();
    } catch (error) { showMessage(error.message, 'error'); }
  }

  async function handleAction(action, user) {
    if (action === 'view') { await viewUser(user); return; }
    if (action === 'edit') { openEdit(user); return; }
    if (action === 'status') {
      var nextStatus = user.status === 'ACTIVE' ? 'INACTIVE' : 'ACTIVE';
      if (!window.confirm((nextStatus === 'INACTIVE' ? 'Deactivate ' : 'Activate ') + user.name + '?')) return;
      try {
        await api('/api/admin/users/' + encodeURIComponent(user.id) + '/status', { method: 'PATCH', body: JSON.stringify({ status: nextStatus }) });
        showMessage('Account status updated. Existing sessions are invalidated.', 'success');
        await loadUsers();
      } catch (error) { showMessage(error.message, 'error'); }
      return;
    }
    if (action === 'reset') {
      if (!window.confirm('Send a password reset link to ' + user.email + '?')) return;
      try {
        var response = await window.NKAuth.request('/api/admin/users/' + encodeURIComponent(user.id) + '/password-reset', { method: 'POST' });
        var result = {}; try { result = await response.json(); } catch (ignore) {}
        if (!response.ok) throw new Error(result.error || 'Could not initiate password reset.');
        showMessage(result.message || 'Password reset initiated.', 'success');
      } catch (error) { showMessage(error.message, 'error'); }
    }
  }

  form.addEventListener('submit', async function (event) {
    event.preventDefault();
    if (!form.reportValidity()) return;
    var user = {
      name: document.getElementById('user-name').value.trim(),
      email: document.getElementById('user-email').value.trim(),
      employeeId: document.getElementById('user-employee').value.trim(),
      phoneNumber: document.getElementById('user-phone').value.trim(),
      designation: document.getElementById('user-designation').value.trim(),
      department: document.getElementById('user-department').value.trim(),
      role: document.getElementById('user-role').value
    };
    var path = '/api/admin/users';
    var options = { method: 'POST', body: JSON.stringify(Object.assign(user, { status: document.getElementById('user-status').value, password: document.getElementById('user-password').value })) };
    if (editingId) {
      path += '/' + encodeURIComponent(editingId);
      options.method = 'PATCH';
      delete user.status; delete user.password;
      if (document.getElementById('user-role').disabled) delete user.role;
      options.body = JSON.stringify(user);
    }
    var save = document.getElementById('save-user');
    save.disabled = true;
    document.getElementById('dialog-message').textContent = 'Saving…';
    try {
      await api(path, options);
      dialog.close();
      showMessage(editingId ? 'User details updated.' : 'User account created.', 'success');
      await loadUsers();
    } catch (error) {
      document.getElementById('dialog-message').textContent = error.message;
    } finally { save.disabled = false; }
  });

  document.getElementById('add-user').addEventListener('click', openCreate);
  dialog.addEventListener('close', function () { form.reset(); document.getElementById('user-password').value = ''; });
  document.getElementById('close-dialog').addEventListener('click', function () { dialog.close(); });
  document.getElementById('cancel-dialog').addEventListener('click', function () { dialog.close(); });
  document.querySelector('[data-close-view]').addEventListener('click', function () { document.getElementById('view-dialog').close(); });
  [roleFilter, statusFilter].forEach(function (filter) { filter.addEventListener('change', loadUsers); });
  search.addEventListener('input', function () { window.clearTimeout(searchTimer); searchTimer = window.setTimeout(loadUsers, 250); });
  loadUsers();
})();
