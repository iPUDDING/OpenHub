# OpenHub

## Cómo subirlo (una sola vez)
1. En github.com creá un repositorio **público** (por ejemplo `openhub`) con "Add a README file".
2. Descomprimí el zip. Entrá a la carpeta, seleccioná **todo** (Ctrl+A), incluida la carpeta `.github`.
3. En el repositorio: **Add file > Upload files**, arrastrá todo y tocá **Commit changes**.
4. Pestaña **Actions**: esperá a que "Compilar OpenHub" quede en verde.
5. A la derecha, en **Releases**, está `OpenHub.exe`. El enlace fijo para compartir es
   `https://github.com/TU-USUARIO/TU-REPO/releases/latest/download/OpenHub.exe`

Si en **Actions** no aparece "Compilar OpenHub", la carpeta `.github` no se subió: usá
**Add file > Create new file**, escribí de nombre `.github/workflows/compilar.yml` y pegá el contenido de ese archivo.

## Cada actualización
Subí de la misma forma el zip nuevo. Los OpenHub compilados así leen la lista
`internal/seed/catalog.json` de este repositorio, así que ven las versiones nuevas sin otro `.exe`
(GitHub puede tardar unos minutos en mostrar el cambio).

## Seguridad
- Activá la verificación en dos pasos en GitHub: quien pueda escribir en el repositorio puede cambiar
  qué descargan tus usuarios.
- En Drive compartí las apps como **Lector**, nunca como "Editor".
- La lista del repositorio no está firmada. No puede reemplazar el programa OpenHub, y los enlaces de
  GitHub tienen que ser de tu usuario y traer huella SHA-256. Las apps de Drive sin huella se comprueban
  sólo por tamaño y por ser un programa de Windows.
- Los `.exe` no tienen firma digital: Windows puede mostrar un aviso.
