// Package web embute o dashboard e a área administrativa no binário.
//
// As páginas são servidas pelo próprio serviço, sem arquivos externos e sem
// acesso à internet, o que mantém o funcionamento offline garantido.
package web

import "embed"

// Files contém o dashboard e a área administrativa (HTML, CSS e JavaScript).
//
//go:embed index.html styles.css app.js admin.html admin.js
var Files embed.FS
