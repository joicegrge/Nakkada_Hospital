(function () {
  'use strict';

  var form = document.getElementById('profile-form');
  var photoInput = document.getElementById('profile-photo');
  var preview = document.getElementById('photo-preview');
  var removePhotoButton = document.getElementById('remove-photo');
  var saveButton = document.getElementById('profile-save');
  var status = document.getElementById('profile-status');
  var removePhoto = false;
  var previewURL = '';

  function initials(name) {
    return String(name || '').trim().split(/\s+/).slice(0, 2).map(function (part) { return part.charAt(0); }).join('').toUpperCase() || '—';
  }

  function setPreviewText(name) {
    if (previewURL) URL.revokeObjectURL(previewURL);
    previewURL = '';
    preview.textContent = initials(name);
  }

  function showMessage(text, state) {
    status.textContent = text;
    status.dataset.state = state || '';
  }

  function display(value) { return value ? String(value) : 'Not provided'; }

  function populate(user) {
    document.getElementById('profile-name').value = user.name || '';
    document.getElementById('profile-email').value = user.email || '';
    document.getElementById('profile-phone').value = user.phoneNumber || '';
    document.querySelector('[data-field="employeeId"]').textContent = display(user.employeeId);
    document.querySelector('[data-field="designation"]').textContent = display(user.designation);
    document.querySelector('[data-field="department"]').textContent = display(user.department);
    document.querySelector('[data-field="role"]').textContent = window.NKAuth.roleDisplayName(user.role);
    document.querySelector('[data-field="status"]').textContent = user.status === 'ACTIVE' ? 'Active' : (user.status || 'Not provided');
    var createdAt = user.createdAt ? new Date(user.createdAt) : null;
    document.querySelector('[data-field="createdAt"]').textContent = createdAt && !isNaN(createdAt.getTime()) && createdAt.getFullYear() > 1
      ? new Intl.DateTimeFormat(undefined, { dateStyle: 'long' }).format(createdAt)
      : 'Not provided';
    removePhotoButton.hidden = !user.hasProfilePhoto;
    if (!user.hasProfilePhoto) setPreviewText(user.name);
  }

  async function loadPreview(user) {
    setPreviewText(user.name);
    if (!user.hasProfilePhoto) return;
    try {
      var response = await window.NKAuth.request('/api/auth/profile-photo', { handleUnauthorized: false });
      if (!response.ok) return;
      previewURL = URL.createObjectURL(await response.blob());
      var image = document.createElement('img');
      image.src = previewURL;
      image.alt = 'Current profile photo';
      preview.replaceChildren(image);
    } catch (error) { /* The initials preview is a safe fallback. */ }
  }

  photoInput.addEventListener('change', function () {
    removePhoto = false;
    var file = photoInput.files && photoInput.files[0];
    if (!file) return;
    if ((file.type && !['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) || file.size > 5 * 1024 * 1024) {
      photoInput.value = '';
      showMessage('Choose a JPEG, PNG, or WebP image no larger than 5 MB.', 'error');
      return;
    }
    if (previewURL) URL.revokeObjectURL(previewURL);
    previewURL = URL.createObjectURL(file);
    var image = document.createElement('img');
    image.src = previewURL;
    image.alt = 'Selected profile photo preview';
    preview.replaceChildren(image);
    showMessage('', '');
  });

  removePhotoButton.addEventListener('click', function () {
    removePhoto = true;
    photoInput.value = '';
    setPreviewText(document.getElementById('profile-name').value);
    showMessage('The current photo will be removed when you save.', '');
  });

  form.addEventListener('submit', async function (event) {
    event.preventDefault();
    if (!form.reportValidity()) return;
    var payload = new FormData();
    payload.append('name', document.getElementById('profile-name').value.trim());
    payload.append('phoneNumber', document.getElementById('profile-phone').value.trim());
    if (photoInput.files && photoInput.files[0]) payload.append('photo', photoInput.files[0]);
    if (removePhoto) payload.append('removePhoto', 'true');

    saveButton.disabled = true;
    saveButton.setAttribute('aria-busy', 'true');
    showMessage('Saving your profile…', '');
    try {
      var response = await window.NKAuth.updateProfile(payload);
      var result = {};
      try { result = await response.json(); } catch (ignore) {}
      if (!response.ok) {
        showMessage(result.error || 'Your profile could not be updated. Please try again.', 'error');
        return;
      }
      removePhoto = false;
      photoInput.value = '';
      var refreshed = await window.NKAuth.refreshProfile();
      var user = refreshed.state === 'valid' ? refreshed.user : result.user;
      if (user) {
        populate(user);
        await loadPreview(user);
      }
      showMessage('Your profile has been saved.', 'success');
    } catch (error) {
      showMessage('Cannot reach the hospital API. Your changes were not confirmed.', 'error');
    } finally {
      saveButton.disabled = false;
      saveButton.removeAttribute('aria-busy');
    }
  });

  window.NKAuth.verifySession().then(function (session) {
    if (session.state === 'valid') {
      populate(session.user);
      loadPreview(session.user);
    }
  });
})();
