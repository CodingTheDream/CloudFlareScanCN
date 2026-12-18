# Draw a simple app icon: rounded square, orange gradient, white bold "CN".
# ASCII only: Windows PowerShell 5.1 reads BOM-less scripts as ANSI.
param(
    [Parameter(Mandatory = $true)][string]$OutPng,
    [int]$Size = 1024
)
Add-Type -AssemblyName System.Drawing
$bmp = New-Object System.Drawing.Bitmap $Size, $Size
$g = [System.Drawing.Graphics]::FromImage($bmp)
$g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
$g.TextRenderingHint = [System.Drawing.Text.TextRenderingHint]::AntiAliasGridFit
$g.Clear([System.Drawing.Color]::Transparent)

$r = [int]($Size * 0.22)
$d = 2 * $r
$path = New-Object System.Drawing.Drawing2D.GraphicsPath
$path.AddArc(0, 0, $d, $d, 180, 90)
$path.AddArc($Size - $d, 0, $d, $d, 270, 90)
$path.AddArc($Size - $d, $Size - $d, $d, $d, 0, 90)
$path.AddArc(0, $Size - $d, $d, $d, 90, 90)
$path.CloseFigure()
$c1 = [System.Drawing.Color]::FromArgb(255, 255, 122, 24)
$c2 = [System.Drawing.Color]::FromArgb(255, 246, 130, 31)
$brush = New-Object System.Drawing.Drawing2D.LinearGradientBrush((New-Object System.Drawing.Point(0, 0)), (New-Object System.Drawing.Point($Size, $Size)), $c1, $c2)
$g.FillPath($brush, $path)

$font = New-Object System.Drawing.Font("Segoe UI", ($Size * 0.50), [System.Drawing.FontStyle]::Bold, [System.Drawing.GraphicsUnit]::Pixel)
$sf = New-Object System.Drawing.StringFormat
$sf.Alignment = [System.Drawing.StringAlignment]::Center
$sf.LineAlignment = [System.Drawing.StringAlignment]::Center
$rect = New-Object System.Drawing.RectangleF(($Size * 0.017), 0, $Size, $Size)
$g.DrawString("CN", $font, [System.Drawing.Brushes]::White, $rect, $sf)

$bmp.Save($OutPng, [System.Drawing.Imaging.ImageFormat]::Png)
$g.Dispose()
$bmp.Dispose()
"saved=$OutPng size=${Size}x${Size}"
