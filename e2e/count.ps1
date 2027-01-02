# Succeeds when the red count is on the bell in the taskbar.
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
$bounds = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$taskbar = New-Object System.Drawing.Bitmap 120, 48
[System.Drawing.Graphics]::FromImage($taskbar).CopyFromScreen(760, $bounds.Height - 48, 0, 0, $taskbar.Size)
$red = 0
foreach ($x in 0..119) { foreach ($y in 0..47) {
  $pixel = $taskbar.GetPixel($x, $y)
  if ([Math]::Abs($pixel.R - 0xd7) -lt 12 -and $pixel.G -lt 20 -and [Math]::Abs($pixel.B - 0x15) -lt 20) { $red++ }
} }
"$red red pixels"
exit [int]($red -lt 20)
