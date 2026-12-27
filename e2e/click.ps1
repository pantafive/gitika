Add-Type -Name Mouse -Namespace User32 -MemberDefinition @'
[DllImport("user32.dll")] public static extern bool SetCursorPos(int x, int y);
[DllImport("user32.dll")] public static extern void mouse_event(int flags, int x, int y, int data, int extra);
'@
[User32.Mouse]::SetCursorPos($args[0], $args[1])
[User32.Mouse]::mouse_event(2, 0, 0, 0, 0)
[User32.Mouse]::mouse_event(4, 0, 0, 0, 0)
