/* Meter · 登录页交互（原型：本地校验 + 演示账号） */
(function () {
  const form = document.getElementById('loginForm');
  const email = document.getElementById('email');
  const password = document.getElementById('password');
  const eye = document.getElementById('eyeBtn');
  const submit = document.getElementById('submitBtn');
  const err = document.getElementById('loginError');
  const note = document.getElementById('loginNote');
  const sso = document.getElementById('ssoBtn');

  const params = new URLSearchParams(location.search);
  if (params.get('logout')) {
    note.hidden = false;
    note.textContent = '已安全退出登录。再次登录需要重新验证身份。';
  } else if (params.get('switch')) {
    note.hidden = false;
    note.textContent = '当前账号已保留会话，请输入要切换的账号。';
  } else if (params.get('expired')) {
    note.hidden = false;
    note.textContent = '登录已过期，请重新登录。';
  }

  email.value = 'lina@example.com';
  password.value = 'meter2026';

  eye.addEventListener('click', () => {
    const show = password.type === 'password';
    password.type = show ? 'text' : 'password';
    eye.textContent = show ? '隐藏' : '显示';
  });

  function fail(msg) {
    err.textContent = msg;
    note.hidden = true;
  }

  function done(btn, label) {
    btn.disabled = true;
    btn.textContent = label;
  }

  form.addEventListener('submit', e => {
    e.preventDefault();
    const mail = email.value.trim();
    const pwd = password.value;
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(mail)) return fail('请输入有效的工作邮箱。');
    if (pwd.length < 8) return fail('密码至少 8 位。');
    err.textContent = '';
    done(submit, '正在验证…');
    setTimeout(() => { location.href = 'console-rail.html'; }, 620);
  });

  sso.addEventListener('click', () => {
    done(sso, '正在跳转 SSO…');
    setTimeout(() => { location.href = 'console-rail.html'; }, 820);
  });

  [email, password].forEach(el => el.addEventListener('input', () => { err.textContent = ''; }));
})();