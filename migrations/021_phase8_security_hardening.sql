INSERT INTO auth_role_permissions (role_id, permission_id)
VALUES ('admin', 'users.manage')
ON CONFLICT (role_id, permission_id) DO NOTHING;

UPDATE auth_roles
SET description = '完整业务和普通用户管理权限，不能授予或修改所有者'
WHERE id = 'admin';
