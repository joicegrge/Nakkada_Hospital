(function (global) {
  'use strict';

  var API_BASE_URL = global.NAKKADA_API_BASE_URL || 'https://nakkada-hospital-demo.onrender.com';
  var TOKEN_KEY = 'nakkada_access_token';
  var LOGIN_PAGE = 'login.html';
  var DASHBOARD_PAGE = 'index.html';
  var ROLE_NAMES = {
    ADMIN: 'Hospital Administrator',
    DOCTOR: 'Doctor',
    CLINICAL_DOCUMENTATION_ASSISTANT: 'Clinical Documentation Assistant'
  };
  var currentUser = null;
  var avatarObjectURL = '';
  var guardRunning = false;
  var guardBlocked = false;
  var guardTimer = 0;

  function getToken() {
    try { return global.sessionStorage.getItem(TOKEN_KEY) || ''; }
    catch (error) { return ''; }
  }

  function setToken(token) {
    if (typeof token !== 'string' || !token) return false;
    try { global.sessionStorage.setItem(TOKEN_KEY, token); return true; }
    catch (error) { return false; }
  }

  function clearSession() {
    try { global.sessionStorage.removeItem(TOKEN_KEY); }
    catch (error) { /* Storage can be unavailable in restricted browser modes. */ }
    currentUser = null;
  }

  function goToLogin() {
    global.location.replace(new URL(LOGIN_PAGE, global.location.href).href);
  }

  async function request(path, options) {
    options = options || {};
    var headers = new Headers(options.headers || {});
    var token = options.token || (options.auth === false ? '' : getToken());
    if (token) headers.set('Authorization', 'Bearer ' + token);
    if (options.body && !(options.body instanceof FormData) && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }

    var response = await global.fetch(API_BASE_URL + path, {
      method: options.method || 'GET',
      headers: headers,
      body: options.body,
      signal: options.signal,
      credentials: 'omit',
      cache: 'no-store'
    });

    if (response.status === 401 && options.handleUnauthorized !== false) {
      clearSession();
      goToLogin();
    }
    return response;
  }

  async function verifySession() {
    var token = getToken();
    if (!token) return { state: 'missing' };
    try {
      var response = await request('/api/auth/me', { token: token, handleUnauthorized: false });
      if (response.status === 401 || response.status === 403) {
        clearSession();
        return { state: 'invalid' };
      }
      if (!response.ok) return { state: 'unavailable' };
      var result = await response.json();
      if (!result || !result.user || !result.user.id || result.user.status !== 'ACTIVE' || !ROLE_NAMES[result.user.role]) {
        clearSession();
        return { state: 'invalid' };
      }
      result.user.permissions = Array.isArray(result.permissions) ? result.permissions : [];
      currentUser = result.user;
      return { state: 'valid', user: result.user };
    } catch (error) {
      return { state: 'unavailable' };
    }
  }

  function renderUser(user) {
    currentUser = user;
    var initials = String(user.name || '').trim().split(/\s+/).slice(0, 2).map(function (part) { return part.charAt(0); }).join('').toUpperCase();
    document.querySelectorAll('[data-profile-avatar]').forEach(function (avatar) { avatar.textContent = initials || '—'; });
    document.querySelectorAll('[data-profile-name]').forEach(function (element) { element.textContent = user.name || 'Name not provided'; });
    document.querySelectorAll('[data-profile-subtitle]').forEach(function (element) { element.textContent = user.designation || ROLE_NAMES[user.role] || user.role || ''; });
    if (global.NK && typeof global.NK.setEditor === 'function' && user.name) global.NK.setEditor(user.name);
    applyNavigationAccess(user);
    if (user.hasProfilePhoto) loadProfilePhoto(true);
    else clearProfilePhoto();
  }

  function applyNavigationAccess(user) {
    var permissions = new Set(user.permissions || []);
    document.querySelectorAll('[data-role-admin]').forEach(function (element) {
      element.hidden = user.role !== 'ADMIN';
    });
    document.querySelectorAll('[data-permission]').forEach(function (element) {
      element.hidden = !permissions.has(element.getAttribute('data-permission'));
    });
    document.querySelectorAll('[data-permission-required]').forEach(function (element) {
      element.hidden = !permissions.has(element.getAttribute('data-permission-required'));
    });
    var required = document.documentElement.getAttribute('data-permission-required');
    if (required && !permissions.has(required)) {
      global.location.replace(allowedLandingPage(permissions));
    }
    var requiredRole = document.documentElement.getAttribute('data-role-required');
    if (requiredRole && user.role !== requiredRole) {
      global.location.replace(allowedLandingPage(permissions));
    }
  }

  function allowedLandingPage(permissions) {
    var candidates = [
      ['dashboard.view', 'index.html'],
      ['op_registration.view', 'op-registration.html'],
      ['initial_assessment.view', 'initial-assessment.html'],
      ['mse.view', 'mental-status-exam.html'],
      ['inpatient_care.view', 'bed-allocation.html'],
      ['reports.view', 'records.html']
    ];
    for (var i = 0; i < candidates.length; i++) {
      if (permissions.has(candidates[i][0])) return new URL(candidates[i][1], global.location.href).href;
    }
    return new URL('profile.html', global.location.href).href;
  }

  function clearProfilePhoto() {
    if (avatarObjectURL) global.URL.revokeObjectURL(avatarObjectURL);
    avatarObjectURL = '';
    document.querySelectorAll('[data-profile-avatar]').forEach(function (avatar) {
      avatar.classList.remove('has-photo');
      var photo = avatar.querySelector('img');
      if (photo) photo.remove();
    });
  }

  async function loadProfilePhoto(force) {
    if (!currentUser || !currentUser.hasProfilePhoto) return;
    if (avatarObjectURL && !force) return;
    try {
      var response = await request('/api/auth/profile-photo', { handleUnauthorized: false });
      if (!response.ok) return;
      var nextURL = global.URL.createObjectURL(await response.blob());
      if (avatarObjectURL) global.URL.revokeObjectURL(avatarObjectURL);
      avatarObjectURL = nextURL;
      document.querySelectorAll('[data-profile-avatar]').forEach(function (avatar) {
        var photo = document.createElement('img');
        photo.className = 'nk-avatar-photo';
        photo.alt = '';
        photo.src = avatarObjectURL;
        avatar.classList.add('has-photo');
        avatar.replaceChildren(photo);
      });
    } catch (error) { /* Initials remain visible when the optional photo is unavailable. */ }
  }

  function showVerificationError() {
    document.body.replaceChildren();
    var main = document.createElement('main');
    main.className = 'nk-auth-error-screen';
    main.setAttribute('role', 'alert');
    main.innerHTML = '<div class="nk-auth-error-card"><h1>Session could not be verified</h1><p>Connect to the hospital API and try again. Your workspace remains locked until your session is verified.</p><div><button type="button" data-auth-retry>Try again</button><a href="login.html">Return to sign in</a></div></div>';
    document.body.appendChild(main);
    document.documentElement.classList.remove('nk-auth-pending');
    var retry = main.querySelector('[data-auth-retry]');
    retry.addEventListener('click', function () { global.location.reload(); });
  }

  async function guardPage() {
    if (!document.documentElement.hasAttribute('data-auth-protected')) return;
    if (guardRunning || guardBlocked) return;
    if (!getToken()) { goToLogin(); return; }
    guardRunning = true;
    try {
      var result = await verifySession();
      if (result.state === 'valid') {
        renderUser(result.user);
        if (document.documentElement.hasAttribute('data-role-required') && result.user.role !== document.documentElement.getAttribute('data-role-required')) return;
        var requiredPermission = document.documentElement.getAttribute('data-permission-required');
        if (requiredPermission && !(result.user.permissions || []).includes(requiredPermission)) return;
        document.documentElement.classList.remove('nk-auth-pending');
        if (!guardTimer) guardTimer = global.setInterval(guardPage, 60000);
        return;
      }
      if (result.state === 'invalid' || result.state === 'missing') { goToLogin(); return; }
      guardBlocked = true;
      if (guardTimer) global.clearInterval(guardTimer);
      showVerificationError();
    } finally {
      guardRunning = false;
    }
  }

  async function logout() {
    document.documentElement.classList.add('nk-auth-pending');
    var token = getToken();
    if (token) {
      var controller = new AbortController();
      var timeout = global.setTimeout(function () { controller.abort(); }, 5000);
      try {
        await request('/api/auth/logout', {
          method: 'POST', token: token, auth: false,
          handleUnauthorized: false, signal: controller.signal
        });
      } catch (error) {
        // Clear local access even if the API cannot be reached; its token expires in 8 hours.
      } finally {
        global.clearTimeout(timeout);
      }
    }
    clearSession();
    goToLogin();
  }

  document.addEventListener('click', function (event) {
    var button = event.target.closest('[data-nk-logout]');
    if (!button) return;
    button.disabled = true;
    button.setAttribute('aria-busy', 'true');
    logout();
  });

  global.addEventListener('pagehide', function () {
    if (document.documentElement.hasAttribute('data-auth-protected')) {
      document.documentElement.classList.add('nk-auth-pending');
    }
  });
  global.addEventListener('pageshow', function (event) {
    if (event.persisted && document.documentElement.hasAttribute('data-auth-protected')) guardPage();
  });
  global.addEventListener('focus', function () {
    if (document.documentElement.hasAttribute('data-auth-protected')) guardPage();
  });
  document.addEventListener('visibilitychange', function () {
    if (!document.hidden && document.documentElement.hasAttribute('data-auth-protected')) guardPage();
  });

  global.NKAuth = {
    apiBaseURL: API_BASE_URL,
    getToken: getToken,
    setToken: setToken,
    clearSession: clearSession,
    request: request,
    verifySession: verifySession,
    getCurrentUser: function () { return currentUser; },
    hasPermission: function (permission) { return !!currentUser && (currentUser.role === 'ADMIN' || (currentUser.permissions || []).indexOf(permission) >= 0); },
    roleDisplayName: function (role) { return ROLE_NAMES[role] || role || 'Not provided'; },
    updateProfile: function (formData) { return request('/api/auth/profile', { method: 'PATCH', body: formData }); },
    refreshProfile: async function () {
      var result = await verifySession();
      if (result.state === 'valid') renderUser(result.user);
      return result;
    },
    redirectToDashboard: function () {
      if (currentUser && currentUser.role === 'CLINICAL_DOCUMENTATION_ASSISTANT') {
        global.location.replace(allowedLandingPage(new Set(currentUser.permissions || [])));
        return;
      }
      global.location.replace(new URL(DASHBOARD_PAGE, global.location.href).href);
    }
  };

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', guardPage, { once: true });
  else guardPage();
})(window);
