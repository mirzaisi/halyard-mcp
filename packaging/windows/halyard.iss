; Halyard's Windows setup: Halyard-Setup-<version>.exe, built with Inno Setup 6.7 or later
; (https://jrsoftware.org/isinfo.php) by packaging/release, which passes the defines below:
;
;   ISCC.exe /DAppVersion=0.1.0 /DNumVersion=0.1.0 /DSourceDir=<folder laid out like the zip's Halyard folder>
;            /DImageDir=<folder with the logo PNGs> /O<out> /FHalyard-Setup-0.1.0 packaging\windows\halyard.iss
;
; What it does:
; - Installs for the current person only, without administrator rights, into %LOCALAPPDATA%\Programs\Halyard:
;   the same place and layout as install.ps1 and the zip (bin\ with the three programs; data\ is made by the
;   programs at their first start and is never part of this package).
; - Over an older Halyard (from this setup, install.ps1 or the zip): closes Halyard's own window and background
;   program from that folder, renames the old programs to *.old-<time> (a program an AI app still runs can be
;   renamed but not overwritten, as install.ps1 does), writes the new ones and starts the background program again
;   if it was running. If the install fails, the old programs are put back. data\, the linked phone and the
;   settings are never touched. Refuses an older version than the one installed.
; - Changes no other program's settings: adding Halyard to AI apps stays in Halyard's window.
; - Uninstall (Windows Settings > Apps > Installed apps) runs "halyard.exe uninstall --quiet" (Halyard's own
;   entries in AI apps and start at sign-in go) and removes the programs. The archive (data\) stays unless the
;   person ticks "Also delete my saved chats" and answers Yes to a second question (No is the default). Then data\
;   and its key in Windows Credential Manager go, and never through a link inside data\; nothing is deleted while
;   Halyard's background program from this folder still runs.
;
; Switches besides Inno Setup's own (/VERYSILENT, /SUPPRESSMSGBOXES, /NORESTART, /LOG=<file>, /DIR=<folder>):
;   /UPDATE=1        for Halyard's Update button: after the update the window opens again (with /VERYSILENT)
;   /DESKTOPICON=1   silent install with a desktop icon
;   /DELETEARCHIVE=1 silent uninstall that also deletes the archive and its key (not while the background program
;                    still runs)
; Every run writes a log to %TEMP%\Setup Log <date> #<n>.txt (or to /LOG=<file>).
;
; /DTestId=<id> builds a setup for packaging/installtest: its own app id and name, and the Start menu and desktop
; shortcuts inside the install folder, so a test never touches the real install or the person's menus.

#ifndef AppVersion
  #error Give /DAppVersion=<version>
#endif
#ifndef NumVersion
  #define NumVersion "0.0.0"
#endif
#ifndef SourceDir
  #error Give /DSourceDir=<folder with README.txt, LICENSE, THIRD_PARTY_NOTICES.md and bin\>
#endif
#ifndef ImageDir
  #error Give /DImageDir=<folder with logo-64.png, logo-128.png and logo-256.png>
#endif

#ifdef TestId
  #define AppIdent "HalyardInstallTest-" + TestId
  #define AppTitle "Halyard install test " + TestId
  #define MenuDir "{app}\test-start-menu"
  #define DesktopDir "{app}\test-desktop"
#else
  #define AppIdent "Halyard"
  #define AppTitle "Halyard"
  #define MenuDir "{userprograms}"
  #define DesktopDir "{userdesktop}"
#endif

[Setup]
AppId={#AppIdent}
AppName={#AppTitle}
AppVersion={#AppVersion}
AppVerName={#AppTitle} {#AppVersion}
AppPublisher=mirzaisi on GitHub
AppPublisherURL=https://github.com/mirzaisi/halyard-mcp
AppSupportURL=https://github.com/mirzaisi/halyard-mcp/issues
AppComments=WhatsApp for your AI app. Not affiliated with WhatsApp or Meta.
VersionInfoVersion={#NumVersion}
VersionInfoProductVersion={#NumVersion}
VersionInfoProductTextVersion={#AppVersion}
VersionInfoDescription={#AppTitle} setup
DefaultDirName={localappdata}\Programs\Halyard
UsePreviousAppDir=yes
DirExistsWarning=no
DisableWelcomePage=yes
DisableDirPage=yes
DisableProgramGroupPage=yes
DisableReadyMemo=yes
DisableReadyPage=no
DisableFinishedPage=no
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
CloseApplications=no
RestartApplications=no
; no file type is registered: this tells Explorer to draw icons afresh at the end (it caches a program's picture
; by its path, so an update could keep showing an older one)
ChangesAssociations=yes
SetupLogging=yes
SetupMutex=HalyardSetup-{#AppIdent}
ShowLanguageDialog=no
LanguageDetectionMethod=uilanguage
WizardStyle=modern dynamic
WizardImageFile={#ImageDir}\logo-256.png
WizardImageStretch=no
WizardSmallImageFile={#ImageDir}\logo-64.png,{#ImageDir}\logo-128.png
SetupIconFile=..\..\assets\halyard.ico
UninstallDisplayIcon={app}\bin\halyard.exe
UninstallDisplayName={#AppTitle}
UninstallFilesDir={app}\uninstall
Compression=lzma2/max
SolidCompression=yes
OutputBaseFilename=Halyard-Setup-{#AppVersion}

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
Name: "ar"; MessagesFile: "compiler:Languages\Arabic.isl"
Name: "de"; MessagesFile: "compiler:Languages\German.isl"
Name: "es"; MessagesFile: "compiler:Languages\Spanish.isl"
Name: "ptbr"; MessagesFile: "compiler:Languages\BrazilianPortuguese.isl"
Name: "tr"; MessagesFile: "compiler:Languages\Turkish.isl"

[Messages]
en.WindowsVersionNotSupported=Halyard needs Windows 10 or 11 (64-bit). Nothing was installed.
en.OnlyOnTheseArchitectures=Halyard needs 64-bit Windows 10 or 11. Nothing was installed.

[CustomMessages]
; %1 in ReadyNew and %3 in ReadyUpdate are the Install button's name. Translations are machine-written, like the
; window's (locales/app), and use the same words and the same form of address.
en.TitleNew=Install Halyard
en.TitleUpdate=Update Halyard
en.Subtitle=Halyard lets your AI app read the WhatsApp chats you choose.
en.ReadyNew=Halyard will be installed for you on this computer. No administrator rights are needed.%n%nClick "%1" to start.
en.ReadyUpdate=Halyard %1 is on this computer. Click "%3" to update it to %2.%n%nHalyard closes for a moment and starts again. Your saved chats, your linked phone and your settings stay as they are.
en.Downgrade=A newer Halyard (%1) is already on this computer. This setup holds the older version %2, so nothing will be changed.
en.DesktopIcon=Also put an icon on the desktop
en.OpenHalyard=Open Halyard
en.ReopenApp=To finish, quit %1 completely and open it again. Closing its window may not be enough: if its icon is near the clock, right-click it and choose Quit or Exit.
en.ReopenAnyApp=To finish, quit your AI app completely and open it again. Closing its window may not be enough: if its icon is near the clock, right-click it and choose Quit or Exit.
en.ReopenProjects=In a Claude project or Claude Code, a new chat or thread is enough.
en.RemoveTitle=Remove Halyard
en.RemoveText=Halyard will be removed from this computer and from your AI apps. Your saved chats stay on this computer, encrypted, so you can install Halyard again later and go on. Your phone still lists this computer under Linked devices in WhatsApp: remove it there too.
en.RemoveArchive=Also delete my saved chats
en.RemoveWarning=Warning: this deletes every chat Halyard saved on this computer. Copies of its data folder can no longer be opened either. It cannot be undone.
en.RemoveSure=This deletes your saved messages for good. Delete them?
en.ArchiveKept=Your saved chats were not deleted, because Halyard was still running. They stay encrypted in %1. To delete them, restart the computer and then delete that folder.
en.ArchivePartly=Some of your saved chats in %1 could not be deleted. What is left stays encrypted. You can delete that folder yourself.
en.RemoveButton=Remove

ar.TitleNew=تثبيت Halyard
ar.TitleUpdate=تحديث Halyard
ar.Subtitle=يتيح Halyard لتطبيق الذكاء الاصطناعي لديك قراءة محادثات واتساب التي تختارها.
ar.ReadyNew=سيُثبَّت Halyard لك على هذا الكمبيوتر. لا حاجة إلى صلاحيات المسؤول.%n%nانقر على "%1" للبدء.
ar.ReadyUpdate=يوجد Halyard %1 على هذا الكمبيوتر. انقر على "%3" لتحديثه إلى %2.%n%nسيُغلَق Halyard لحظة ثم يعمل من جديد. تبقى محادثاتك المحفوظة وهاتفك المرتبط وإعداداتك كما هي.
ar.Downgrade=يوجد على هذا الكمبيوتر إصدار أحدث من Halyard (%1). يحتوي هذا المثبّت على الإصدار الأقدم %2، لذلك لن يتغير شيء.
ar.DesktopIcon=ضع أيضًا أيقونة على سطح المكتب
ar.OpenHalyard=افتح Halyard
ar.ReopenApp=للإنهاء، أغلق %1 تمامًا ثم افتحه من جديد. قد لا يكفي إغلاق نافذته: إذا كانت أيقونته بجانب الساعة، فانقر عليها بزر الفأرة الأيمن واختر إنهاء (Quit أو Exit).
ar.ReopenAnyApp=للإنهاء، أغلق تطبيق الذكاء الاصطناعي تمامًا ثم افتحه من جديد. قد لا يكفي إغلاق نافذته: إذا كانت أيقونته بجانب الساعة، فانقر عليها بزر الفأرة الأيمن واختر إنهاء (Quit أو Exit).
ar.ReopenProjects=في مشروع Claude أو في Claude Code تكفي محادثة أو سلسلة جديدة.
ar.RemoveTitle=إزالة Halyard
ar.RemoveText=ستتم إزالة Halyard من هذا الكمبيوتر ومن تطبيقات الذكاء الاصطناعي لديك. تبقى محادثاتك المحفوظة على هذا الكمبيوتر مشفّرة، لذا يمكنك تثبيت Halyard لاحقًا والمتابعة. سيظل هاتفك يعرض هذا الكمبيوتر ضمن «الأجهزة المرتبطة» في واتساب: أزله من هناك أيضًا.
ar.RemoveArchive=احذف محادثاتي المحفوظة أيضًا
ar.RemoveWarning=تحذير: سيؤدي هذا إلى حذف كل المحادثات التي حفظها Halyard على هذا الكمبيوتر. ولن يمكن فتح نسخ مجلد بياناته أيضًا. لا يمكن التراجع عن ذلك.
ar.RemoveSure=سيؤدي هذا إلى حذف رسائلك المحفوظة نهائيًا. هل تريد حذفها؟
ar.ArchiveKept=لم تُحذف محادثاتك المحفوظة، لأن Halyard كان لا يزال يعمل. تبقى مشفّرة في %1. لحذفها، أعد تشغيل الكمبيوتر ثم احذف ذلك المجلد.
ar.ArchivePartly=تعذّر حذف بعض محادثاتك المحفوظة في %1. ما بقي منها يظل مشفّرًا. يمكنك حذف ذلك المجلد بنفسك.
ar.RemoveButton=إزالة

de.TitleNew=Halyard installieren
de.TitleUpdate=Halyard aktualisieren
de.Subtitle=Mit Halyard kann deine KI-App die WhatsApp-Chats lesen, die du auswählst.
de.ReadyNew=Halyard wird für dich auf diesem Computer installiert. Administratorrechte sind nicht nötig.%n%nKlicke auf „%1“, um zu beginnen.
de.ReadyUpdate=Halyard %1 ist auf diesem Computer. Klicke auf „%3“, um auf %2 zu aktualisieren.%n%nHalyard schließt sich kurz und startet dann wieder. Deine gespeicherten Chats, dein verknüpftes Telefon und deine Einstellungen bleiben, wie sie sind.
de.Downgrade=Auf diesem Computer ist schon ein neueres Halyard (%1). Dieses Setup enthält die ältere Version %2, daher wird nichts geändert.
de.DesktopIcon=Auch ein Symbol auf den Desktop legen
de.OpenHalyard=Halyard öffnen
de.ReopenApp=Beende zum Abschluss %1 ganz und öffne es wieder. Das Fenster zu schließen reicht vielleicht nicht: Ist sein Symbol neben der Uhr, klicke es mit der rechten Maustaste an und wähle Beenden (Quit oder Exit).
de.ReopenAnyApp=Beende zum Abschluss deine KI-App ganz und öffne sie wieder. Das Fenster zu schließen reicht vielleicht nicht: Ist ihr Symbol neben der Uhr, klicke es mit der rechten Maustaste an und wähle Beenden (Quit oder Exit).
de.ReopenProjects=In einem Claude-Projekt oder in Claude Code reicht ein neuer Chat oder Thread.
de.RemoveTitle=Halyard entfernen
de.RemoveText=Halyard wird von diesem Computer und aus deinen KI-Apps entfernt. Deine gespeicherten Chats bleiben verschlüsselt auf diesem Computer. So kannst du Halyard später wieder installieren und weitermachen. Dein Telefon zeigt diesen Computer weiter unter „Verknüpfte Geräte“ in WhatsApp: Entferne ihn auch dort.
de.RemoveArchive=Auch meine gespeicherten Chats löschen
de.RemoveWarning=Achtung: Das löscht alle Chats, die Halyard auf diesem Computer gespeichert hat. Auch Kopien seines Datenordners lassen sich dann nicht mehr öffnen. Das lässt sich nicht rückgängig machen.
de.RemoveSure=Damit werden deine gespeicherten Nachrichten endgültig gelöscht. Löschen?
de.ArchiveKept=Deine gespeicherten Chats wurden nicht gelöscht, weil Halyard noch lief. Sie bleiben verschlüsselt in %1. Um sie zu löschen, starte den Computer neu und lösche dann diesen Ordner.
de.ArchivePartly=Einige deiner gespeicherten Chats in %1 konnten nicht gelöscht werden. Was übrig ist, bleibt verschlüsselt. Du kannst diesen Ordner selbst löschen.
de.RemoveButton=Entfernen

es.TitleNew=Instalar Halyard
es.TitleUpdate=Actualizar Halyard
es.Subtitle=Halyard permite que tu app de IA lea los chats de WhatsApp que elijas.
es.ReadyNew=Halyard se instalará para ti en esta computadora. No hacen falta permisos de administrador.%n%nHaz clic en «%1» para empezar.
es.ReadyUpdate=Halyard %1 está en esta computadora. Haz clic en «%3» para actualizarlo a %2.%n%nHalyard se cierra un momento y vuelve a abrirse. Tus chats guardados, tu teléfono vinculado y tus ajustes se quedan como están.
es.Downgrade=Ya hay un Halyard más nuevo (%1) en esta computadora. Este instalador tiene la versión anterior %2, así que no se cambiará nada.
es.DesktopIcon=Poner también un icono en el escritorio
es.OpenHalyard=Abrir Halyard
es.ReopenApp=Para terminar, sal de %1 por completo y vuelve a abrirlo. Cerrar su ventana puede no bastar: si su icono está junto al reloj, haz clic derecho en él y elige Salir (Quit o Exit).
es.ReopenAnyApp=Para terminar, sal de tu app de IA por completo y vuelve a abrirla. Cerrar su ventana puede no bastar: si su icono está junto al reloj, haz clic derecho en él y elige Salir (Quit o Exit).
es.ReopenProjects=En un proyecto de Claude o en Claude Code, basta con un chat o hilo nuevo.
es.RemoveTitle=Quitar Halyard
es.RemoveText=Halyard se quitará de esta computadora y de tus apps de IA. Tus chats guardados se quedan en esta computadora, cifrados, así que puedes volver a instalar Halyard más tarde y seguir. Tu teléfono sigue mostrando esta computadora en Dispositivos vinculados de WhatsApp: quítala también ahí.
es.RemoveArchive=Borrar también mis chats guardados
es.RemoveWarning=Atención: esto borra todos los chats que Halyard guardó en esta computadora. Las copias de su carpeta de datos tampoco se podrán abrir. No se puede deshacer.
es.RemoveSure=Esto borra tus mensajes guardados para siempre. ¿Borrarlos?
es.ArchiveKept=Tus chats guardados no se borraron, porque Halyard seguía en marcha. Siguen cifrados en %1. Para borrarlos, reinicia la computadora y luego borra esa carpeta.
es.ArchivePartly=Algunos de tus chats guardados en %1 no se pudieron borrar. Lo que queda sigue cifrado. Puedes borrar esa carpeta tú mismo.
es.RemoveButton=Quitar

ptbr.TitleNew=Instalar o Halyard
ptbr.TitleUpdate=Atualizar o Halyard
ptbr.Subtitle=O Halyard permite que seu app de IA leia as conversas do WhatsApp que você escolher.
ptbr.ReadyNew=O Halyard será instalado para você neste computador. Não é preciso ser administrador.%n%nClique em "%1" para começar.
ptbr.ReadyUpdate=O Halyard %1 está neste computador. Clique em "%3" para atualizá-lo para %2.%n%nO Halyard fecha por um instante e abre de novo. Suas conversas salvas, seu celular conectado e suas configurações continuam como estão.
ptbr.Downgrade=Já existe um Halyard mais novo (%1) neste computador. Este instalador tem a versão mais antiga %2, então nada será alterado.
ptbr.DesktopIcon=Colocar também um ícone na área de trabalho
ptbr.OpenHalyard=Abrir o Halyard
ptbr.ReopenApp=Para terminar, saia do %1 por completo e abra de novo. Fechar a janela pode não bastar: se o ícone estiver perto do relógio, clique nele com o botão direito e escolha Sair (Quit ou Exit).
ptbr.ReopenAnyApp=Para terminar, saia do seu app de IA por completo e abra de novo. Fechar a janela pode não bastar: se o ícone estiver perto do relógio, clique nele com o botão direito e escolha Sair (Quit ou Exit).
ptbr.ReopenProjects=Em um projeto do Claude ou no Claude Code, basta uma conversa ou tópico novo.
ptbr.RemoveTitle=Remover o Halyard
ptbr.RemoveText=O Halyard será removido deste computador e dos seus apps de IA. Suas conversas salvas ficam neste computador, criptografadas, então você pode instalar o Halyard de novo depois e continuar. Seu celular continua mostrando este computador em Dispositivos conectados no WhatsApp: remova-o lá também.
ptbr.RemoveArchive=Apagar também minhas conversas salvas
ptbr.RemoveWarning=Atenção: isso apaga todas as conversas que o Halyard salvou neste computador. Cópias da pasta de dados dele também não poderão mais ser abertas. Não dá para desfazer.
ptbr.RemoveSure=Isso apaga suas mensagens salvas para sempre. Apagar?
ptbr.ArchiveKept=Suas conversas salvas não foram apagadas, porque o Halyard ainda estava em execução. Elas continuam criptografadas em %1. Para apagá-las, reinicie o computador e depois apague essa pasta.
ptbr.ArchivePartly=Algumas das suas conversas salvas em %1 não puderam ser apagadas. O que sobrou continua criptografado. Você mesmo pode apagar essa pasta.
ptbr.RemoveButton=Remover

tr.TitleNew=Halyard’ı kur
tr.TitleUpdate=Halyard’ı güncelle
tr.Subtitle=Halyard, yapay zekâ uygulamanın seçtiğin WhatsApp sohbetlerini okumasını sağlar.
tr.ReadyNew=Halyard bu bilgisayara senin için kurulacak. Yönetici izni gerekmez.%n%nBaşlamak için "%1" düğmesine tıkla.
tr.ReadyUpdate=Bu bilgisayarda Halyard %1 var. %2 sürümüne güncellemek için "%3" düğmesine tıkla.%n%nHalyard kısa bir süre kapanıp yeniden açılır. Kaydedilen sohbetlerin, bağlı telefonun ve ayarların olduğu gibi kalır.
tr.Downgrade=Bu bilgisayarda daha yeni bir Halyard (%1) var. Bu kurulum daha eski olan %2 sürümünü içeriyor; bu yüzden hiçbir şey değiştirilmeyecek.
tr.DesktopIcon=Masaüstüne de bir simge koy
tr.OpenHalyard=Halyard’ı aç
tr.ReopenApp=Bitirmek için %1 uygulamasını tamamen kapatıp yeniden aç. Penceresini kapatmak yetmeyebilir: simgesi saatin yanındaysa ona sağ tıkla ve Çık’ı (Quit veya Exit) seç.
tr.ReopenAnyApp=Bitirmek için yapay zekâ uygulamanı tamamen kapatıp yeniden aç. Penceresini kapatmak yetmeyebilir: simgesi saatin yanındaysa ona sağ tıkla ve Çık’ı (Quit veya Exit) seç.
tr.ReopenProjects=Bir Claude projesinde ya da Claude Code’da yeni bir sohbet ya da konu yeter.
tr.RemoveTitle=Halyard’ı kaldır
tr.RemoveText=Halyard bu bilgisayardan ve yapay zekâ uygulamalarından kaldırılacak. Kaydedilen sohbetlerin bu bilgisayarda şifreli olarak kalır; Halyard’ı sonra yeniden kurup kaldığın yerden devam edebilirsin. Telefonun bu bilgisayarı WhatsApp’ta Bağlı cihazlar altında göstermeye devam eder: onu orada da kaldır.
tr.RemoveArchive=Kaydedilen sohbetlerimi de sil
tr.RemoveWarning=Dikkat: Bu, Halyard’ın bu bilgisayarda kaydettiği bütün sohbetleri siler. Veri klasörünün kopyaları da artık açılamaz. Geri alınamaz.
tr.RemoveSure=Bu, kaydedilen mesajlarını kalıcı olarak siler. Silinsin mi?
tr.ArchiveKept=Kaydedilen sohbetlerin silinmedi, çünkü Halyard hâlâ çalışıyordu. Şifreli olarak %1 klasöründe duruyorlar. Silmek için bilgisayarı yeniden başlat, sonra o klasörü sil.
tr.ArchivePartly=%1 içindeki kaydedilen sohbetlerinin bir kısmı silinemedi. Kalanlar şifreli duruyor. O klasörü kendin silebilirsin.
tr.RemoveButton=Kaldır

[Files]
; The programs first: if a later file fails, they are rolled back and the old ones put back (see DeinitializeSetup).
Source: "{#SourceDir}\bin\halyard.exe"; DestDir: "{app}\bin"; Flags: ignoreversion
Source: "{#SourceDir}\bin\halyard-daemon.exe"; DestDir: "{app}\bin"; Flags: ignoreversion
Source: "{#SourceDir}\bin\halyard-mcp.exe"; DestDir: "{app}\bin"; Flags: ignoreversion
Source: "{#SourceDir}\README.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#SourceDir}\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{#MenuDir}\{#AppTitle}"; Filename: "{app}\bin\halyard.exe"; WorkingDir: "{app}\bin"; Comment: "{cm:Subtitle}"
Name: "{#DesktopDir}\{#AppTitle}"; Filename: "{app}\bin\halyard.exe"; WorkingDir: "{app}\bin"; Comment: "{cm:Subtitle}"; Check: WantDesktopIcon

[Run]
Filename: "{app}\bin\halyard.exe"; WorkingDir: "{app}\bin"; Description: "{cm:OpenHalyard}"; Flags: postinstall nowait skipifsilent

[Code]
const
  FileAttributeReparsePoint = $400;
  StopWaitMs = 20000;
  CredTypeGeneric = 1;

var
  DesktopBox: TNewCheckBox;
  InstalledVersion: String;  // the version already in the install folder; '' if none
  DaemonStopped: Boolean;    // this run closed Halyard's background program
  WindowStopped: Boolean;    // this run closed Halyard's window
  ReopenNames: String;       // AI apps that run this install's halyard-mcp.exe, comma separated
  ReopenUnknown: Boolean;    // ... and one whose name is not known
  RenamedFrom, RenamedTo: TArrayOfString; // old programs set aside by this run
  FilesWritten: Boolean;     // the files were written (ssPostInstall reached)
  DeleteArchive: Boolean;    // uninstall: the person ticked "Also delete my saved chats"

{ Windows Credential Manager: the archive's key is a generic credential named "halyard:store-<id>"
  (internal/keystore through zalando/go-keyring). }
function CredDelete(TargetName: String; CredType: DWORD; Flags: DWORD): BOOL;
  external 'CredDeleteW@advapi32.dll stdcall';

function ParamOn(const Name: String): Boolean;
begin
  Result := ExpandConstant('{param:' + Name + '|0}') = '1';
end;

function BinDir: String;
begin
  Result := AddBackslash(ExpandConstant('{app}')) + 'bin';
end;

{ CutAt returns S up to the first Sep and leaves the rest in S. }
function CutAt(var S: String; const Sep: String): String;
var
  P: Integer;
begin
  P := Pos(Sep, S);
  if P = 0 then
  begin
    Result := S;
    S := '';
  end else
  begin
    Result := Copy(S, 1, P - 1);
    S := Copy(S, P + Length(Sep), Length(S));
  end;
end;

function IsDigit(C: Char): Boolean;
begin
  Result := (C >= '0') and (C <= '9');
end;

{ TakeRun returns the start of S (not empty) that is all digits or all other characters, and leaves the rest
  in S. }
function TakeRun(var S: String): String;
var
  I: Integer;
  D: Boolean;
begin
  D := IsDigit(S[1]);
  I := 1;
  while (I < Length(S)) and (IsDigit(S[I + 1]) = D) do
    I := I + 1;
  Result := Copy(S, 1, I);
  S := Copy(S, I + 1, Length(S));
end;

{ NoLeadingZeros returns the digits D without the zeros in front (at least one digit). }
function NoLeadingZeros(D: String): String;
begin
  while (Length(D) > 1) and (D[1] = '0') do
    D := Copy(D, 2, Length(D));
  Result := D;
end;

{ ComparePart compares one dot-separated part of two pre-release suffixes, run by run: digits as numbers of
  any length, other characters as text, and digits before text. So rc9 is older than rc10, and 2 older than
  10. When one part is the start of the other, the shorter one is older. }
function ComparePart(A, B: String): Integer;
var
  RA, RB: String;
begin
  Result := 0;
  while (Result = 0) and (A <> '') and (B <> '') do
  begin
    RA := TakeRun(A);
    RB := TakeRun(B);
    if IsDigit(RA[1]) and IsDigit(RB[1]) then
    begin
      RA := NoLeadingZeros(RA);
      RB := NoLeadingZeros(RB);
      if Length(RA) <> Length(RB) then
        Result := Length(RA) - Length(RB)
      else
        Result := CompareStr(RA, RB);
    end
    else if IsDigit(RA[1]) then
      Result := -1
    else if IsDigit(RB[1]) then
      Result := 1
    else
      Result := CompareStr(RA, RB);
  end;
  if Result = 0 then
  begin
    if A <> '' then
      Result := 1
    else if B <> '' then
      Result := -1;
  end;
end;

{ CompareVersions compares MAJOR.MINOR.PATCH[-suffix]: below 0 when A is older than B, 0 when the same,
  above 0 when newer. A version with a suffix is older than the same version without one; two suffixes are
  compared part by part (ComparePart), so 0.2.0-rc9 is older than 0.2.0-rc10. }
function CompareVersions(A, B: String): Integer;
var
  NA, NB: String;
  I, X, Y: Integer;
begin
  NA := CutAt(A, '-');
  NB := CutAt(B, '-');
  for I := 1 to 3 do
  begin
    X := StrToIntDef(CutAt(NA, '.'), 0);
    Y := StrToIntDef(CutAt(NB, '.'), 0);
    if X <> Y then
    begin
      Result := X - Y;
      Exit;
    end;
  end;
  if A = B then
    Result := 0
  else if A = '' then
    Result := 1
  else if B = '' then
    Result := -1
  else
  begin
    Result := 0;
    while (Result = 0) and (A <> '') and (B <> '') do
      Result := ComparePart(CutAt(A, '.'), CutAt(B, '.'));
    if Result = 0 then
    begin
      if A <> '' then
        Result := 1
      else if B <> '' then
        Result := -1;
    end;
  end;
end;

{ VersionIn reads the version of the Halyard in Dir from its README.txt, whose first line is
  "Halyard <version> for Windows (64-bit)" for this setup, install.ps1 and the zip alike. Without it, the
  version this setup registered. '' when there is no Halyard. }
function VersionIn(const Dir: String): String;
var
  Lines: TArrayOfString;
  Line: String;
begin
  Result := '';
  if not FileExists(AddBackslash(Dir) + 'bin\halyard.exe') then
    Exit;
  if LoadStringsFromFile(AddBackslash(Dir) + 'README.txt', Lines) and (GetArrayLength(Lines) > 0) then
  begin
    Line := Lines[0];
    if (Copy(Line, 1, 8) = 'Halyard ') and (Pos(' for Windows', Line) > 9) then
      Result := Copy(Line, 9, Pos(' for Windows', Line) - 9);
  end;
  if Result = '' then
    if not RegQueryStringValue(HKCU, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{#AppIdent}_is1',
      'DisplayVersion', Result) then
      Result := '?';
end;

function IsDowngrade: Boolean;
begin
  Result := (InstalledVersion <> '') and (InstalledVersion <> '?') and
    (CompareVersions('{#AppVersion}', InstalledVersion) < 0);
end;

{ AppNameFor names the AI app behind a process, for the "close and open again" sentence. }
function AppNameFor(Exe: String): String;
begin
  Exe := Lowercase(Exe);
  if Exe = 'claude.exe' then Result := 'Claude'
  else if Exe = 'chatgpt.exe' then Result := 'ChatGPT'
  else if Exe = 'codex.exe' then Result := 'Codex'
  else if Exe = 'cursor.exe' then Result := 'Cursor'
  else if (Exe = 'code.exe') or (Exe = 'code - insiders.exe') then Result := 'VS Code'
  else if Exe = 'antigravity.exe' then Result := 'Antigravity'
  else if Exe = 'zed.exe' then Result := 'Zed'
  else if Exe = 'windsurf.exe' then Result := 'Windsurf'
  else Result := '';
end;

procedure AddReopen(const Name: String);
begin
  if Name = '' then
    ReopenUnknown := True
  else if Pos(',' + Name + ',', ',' + ReopenNames + ',') = 0 then
  begin
    if ReopenNames <> '' then
      ReopenNames := ReopenNames + ', ';
    ReopenNames := ReopenNames + Name;
  end;
end;

{ StopHalyard closes Halyard's window and background program when they run from this install's bin folder (never
  a Halyard elsewhere; also a copy this setup has just renamed) and waits until they have ended. A halyard-mcp.exe from that folder belongs to an AI app:
  it keeps running, and its app is noted for the "close and open again" sentence. }
procedure StopHalyard;
var
  Locator, Service, Procs, P, Parents, Parent: Variant;
  I, Pid, ParentPid, Waited: Integer;
  Name, Path, Bin, Query, Pids: String;
begin
  Bin := BinDir;
  Pids := '';
  try
    Locator := CreateOleObject('WbemScripting.SWbemLocator');
    Service := Locator.ConnectServer('.', 'root\CIMV2');
    Procs := Service.ExecQuery('SELECT ProcessId, ParentProcessId, Name, ExecutablePath FROM Win32_Process ' +
      'WHERE Name LIKE ''halyard.exe%'' OR Name LIKE ''halyard-daemon.exe%'' OR Name LIKE ''halyard-mcp.exe%''');
    for I := 0 to Procs.Count - 1 do
    begin
      P := Procs.ItemIndex(I);
      if VarIsNull(P.ExecutablePath) then
        Continue;
      Path := P.ExecutablePath;
      if CompareText(ExtractFileDir(Path), Bin) <> 0 then
        Continue;
      Name := P.Name;
      Name := Lowercase(Name);
      Pid := P.ProcessId;
      if Pos('halyard-mcp.exe', Name) = 1 then
      begin
        ParentPid := P.ParentProcessId;
        Parents := Service.ExecQuery('SELECT Name FROM Win32_Process WHERE ProcessId = ' + IntToStr(ParentPid));
        if Parents.Count > 0 then
        begin
          Parent := Parents.ItemIndex(0);
          Name := Parent.Name;
        end else
          Name := '';
        Log('An AI app (' + Name + ') runs ' + Path + ' (process ' + IntToStr(Pid) + '); it keeps running.');
        AddReopen(AppNameFor(Name));
        Continue;
      end;
      if Pos('halyard-daemon.exe', Name) = 1 then
        DaemonStopped := True
      else
        WindowStopped := True;
      Log('Closing ' + Path + ' (process ' + IntToStr(Pid) + ').');
      P.Terminate(0);
      if Pids <> '' then
        Pids := Pids + ' OR ';
      Pids := Pids + 'ProcessId = ' + IntToStr(Pid);
    end;
    if Pids = '' then
      Exit;
    Query := 'SELECT ProcessId FROM Win32_Process WHERE ' + Pids;
    Waited := 0;
    while (Service.ExecQuery(Query).Count > 0) and (Waited < StopWaitMs) do
    begin
      Sleep(250);
      Waited := Waited + 250;
    end;
    if Waited >= StopWaitMs then
      Log('Halyard''s programs did not end within 20 seconds.');
  except
    Log('Could not list or close Halyard''s programs: ' + GetExceptionMessage);
  end;
end;

function Stamp: String;
begin
  Result := GetDateTimeString('yyyymmddhhnnsszzz', #0, #0);
end;

{ RemoveOldCopies deletes *.old-* programs left by this setup or install.ps1. One an AI app still runs cannot be
  deleted; it goes on a later run. Returns True when an old halyard-mcp.exe is still in use. }
function RemoveOldCopies(const Dir: String): Boolean;
var
  F: TFindRec;
begin
  Result := False;
  if FindFirst(AddBackslash(Dir) + '*.old-*', F) then
  try
    repeat
      if (F.Attributes and FILE_ATTRIBUTE_DIRECTORY) = 0 then
        if not DeleteFile(AddBackslash(Dir) + F.Name) then
        begin
          Log('Still in use, left for a later run: ' + F.Name);
          if Pos('halyard-mcp.exe.old-', Lowercase(F.Name)) = 1 then
            Result := True;
        end;
    until not FindNext(F);
  finally
    FindClose(F);
  end;
end;

{ SetAsideOldPrograms renames the programs of the Halyard in place, so the new ones can be written also while an
  AI app runs halyard-mcp.exe. On failure it puts back what it renamed and returns a message. }
function SetAsideOldPrograms: String;
var
  Names: array of String;
  I, N: Integer;
  From, Dest, S: String;
begin
  Result := '';
  SetArrayLength(Names, 3);
  Names[0] := 'halyard.exe';
  Names[1] := 'halyard-daemon.exe';
  Names[2] := 'halyard-mcp.exe';
  S := Stamp;
  for I := 0 to 2 do
  begin
    From := AddBackslash(BinDir) + Names[I];
    if not FileExists(From) then
      Continue;
    Dest := From + '.old-' + S;
    if not RenameFile(From, Dest) then
    begin
      Result := 'Could not replace ' + From + ' (' + SysErrorMessage(DLLGetLastError) + '). Nothing was changed.';
      Log(Result);
      for N := GetArrayLength(RenamedFrom) - 1 downto 0 do
        RenameFile(RenamedTo[N], RenamedFrom[N]);
      SetArrayLength(RenamedFrom, 0);
      SetArrayLength(RenamedTo, 0);
      Exit;
    end;
    Log('Set aside ' + From + ' as ' + ExtractFileName(Dest));
    N := GetArrayLength(RenamedFrom);
    SetArrayLength(RenamedFrom, N + 1);
    SetArrayLength(RenamedTo, N + 1);
    RenamedFrom[N] := From;
    RenamedTo[N] := Dest;
  end;
end;

{ PutBackOldPrograms undoes SetAsideOldPrograms after a failed or cancelled install. }
procedure PutBackOldPrograms;
var
  N: Integer;
begin
  for N := GetArrayLength(RenamedFrom) - 1 downto 0 do
  begin
    if FileExists(RenamedFrom[N]) then
      DeleteFile(RenamedFrom[N]);
    if RenameFile(RenamedTo[N], RenamedFrom[N]) then
      Log('Put back ' + RenamedFrom[N])
    else
      Log('Could not put back ' + RenamedFrom[N] + ' from ' + RenamedTo[N]);
  end;
  SetArrayLength(RenamedFrom, 0);
  SetArrayLength(RenamedTo, 0);
end;

procedure StartProgram(const Name: String; Show: Integer);
var
  Code: Integer;
begin
  if ShellExec('', AddBackslash(BinDir) + Name, '', BinDir, Show, ewNoWait, Code) then
    Log('Started ' + Name)
  else
    Log('Could not start ' + Name + ': ' + SysErrorMessage(Code));
end;

function ReopenSentence: String;
begin
  if (ReopenNames <> '') and not ReopenUnknown then
    Result := FmtMessage(CustomMessage('ReopenApp'), [ReopenNames])
  else
    Result := CustomMessage('ReopenAnyApp');
  if Pos('Claude', ReopenNames) > 0 then
    Result := Result + ' ' + CustomMessage('ReopenProjects');
end;

{ ---- Setup ---- }

function WantDesktopIcon: Boolean;
begin
  if WizardSilent or (DesktopBox = nil) then
    Result := ParamOn('DESKTOPICON')
  else
    Result := DesktopBox.Checked;
end;

function InstallButtonName: String;
begin
  Result := SetupMessage(msgButtonInstall);
  StringChangeEx(Result, '&', '', True);
end;

procedure InitializeWizard;
begin
  DesktopBox := TNewCheckBox.Create(WizardForm);
  DesktopBox.Parent := WizardForm.ReadyPage;
  DesktopBox.Left := WizardForm.ReadyLabel.Left;
  DesktopBox.Width := WizardForm.ReadyLabel.Width;
  DesktopBox.Height := ScaleY(17);
  DesktopBox.Caption := CustomMessage('DesktopIcon');
  DesktopBox.Checked := False;
end;

procedure CurPageChanged(CurPageID: Integer);
var
  Grow: Integer;
begin
  if CurPageID = wpReady then
  begin
    InstalledVersion := VersionIn(WizardDirValue);
    WizardForm.PageDescriptionLabel.Caption := CustomMessage('Subtitle');
    if (InstalledVersion = '') or (InstalledVersion = '?') then
    begin
      { '?': programs whose version is not known; they are replaced as in an update. }
      if InstalledVersion = '' then
        WizardForm.PageNameLabel.Caption := CustomMessage('TitleNew')
      else
        WizardForm.PageNameLabel.Caption := CustomMessage('TitleUpdate');
      WizardForm.ReadyLabel.Caption := FmtMessage(CustomMessage('ReadyNew'), [InstallButtonName]);
    end else
    begin
      WizardForm.PageNameLabel.Caption := CustomMessage('TitleUpdate');
      if IsDowngrade then
        WizardForm.ReadyLabel.Caption := FmtMessage(CustomMessage('Downgrade'), [InstalledVersion, '{#AppVersion}'])
      else
        WizardForm.ReadyLabel.Caption := FmtMessage(CustomMessage('ReadyUpdate'), [InstalledVersion, '{#AppVersion}', InstallButtonName]);
      DesktopBox.Checked := FileExists(ExpandConstant('{#DesktopDir}\{#AppTitle}.lnk'));
    end;
    WizardForm.AdjustLabelHeight(WizardForm.ReadyLabel);
    DesktopBox.Top := WizardForm.ReadyLabel.Top + WizardForm.ReadyLabel.Height + ScaleY(16);
    DesktopBox.Visible := not IsDowngrade;
    { Silent runs go on to PrepareToInstall, which refuses with a message in the log and exit code 7. }
    WizardForm.NextButton.Enabled := WizardSilent or not IsDowngrade;
  end else if (CurPageID = wpFinished) and ((ReopenNames <> '') or ReopenUnknown) then
  begin
    WizardForm.FinishedLabel.Caption := ReopenSentence + #13#10#13#10 + WizardForm.FinishedLabel.Caption;
    Grow := WizardForm.AdjustLabelHeight(WizardForm.FinishedLabel);
    WizardForm.RunList.Top := WizardForm.RunList.Top + Grow;
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  Result := '';
  InstalledVersion := VersionIn(ExpandConstant('{app}'));
  Log('Installed: ' + InstalledVersion + '; this setup: {#AppVersion}; folder: ' + ExpandConstant('{app}'));
  if IsDowngrade then
  begin
    Result := FmtMessage(CustomMessage('Downgrade'), [InstalledVersion, '{#AppVersion}']);
    Log('Refused: ' + Result);
    Exit;
  end;
  StopHalyard;
  Result := SetAsideOldPrograms;
  { Task Scheduler starts the background program every 5 minutes when it does not run: one that started between the
    two steps above is the old version. From here on there is no program it could start until the new one is there. }
  if Result = '' then
    StopHalyard;
  if Result <> '' then
  begin
    if DaemonStopped then
      StartProgram('halyard-daemon.exe', SW_HIDE);
    if WindowStopped then
      StartProgram('halyard.exe', SW_SHOWNORMAL);
  end;
end;

{ An update brings a start task of an older Halyard up to date at once, without opening the window: halyard.exe
  setup (command line only, hidden) replaces the task only when start at sign-in is on with an older definition.
  A task the person switched off is gone, and stays off. }
procedure UpdateStartTask;
var
  Code: Integer;
begin
  if Exec(AddBackslash(BinDir) + 'halyard.exe', 'setup --json', BinDir, SW_HIDE, ewWaitUntilTerminated, Code) then
    Log('halyard.exe setup: exit ' + IntToStr(Code))
  else
    Log('Could not run halyard.exe setup: ' + SysErrorMessage(Code));
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  StillInUse: Boolean;
begin
  if CurStep <> ssPostInstall then
    Exit;
  FilesWritten := True;
  SetArrayLength(RenamedFrom, 0);
  SetArrayLength(RenamedTo, 0);
  StillInUse := RemoveOldCopies(BinDir);
  RemoveOldCopies(ExpandConstant('{app}'));
  if StillInUse and (ReopenNames = '') then
    ReopenUnknown := True;
  if not StillInUse then
  begin
    ReopenNames := '';
    ReopenUnknown := False;
  end;
  if StillInUse then
    Log('Reopen needed: ' + ReopenSentence);
  UpdateStartTask;
  if DaemonStopped then
    StartProgram('halyard-daemon.exe', SW_HIDE);
  if ParamOn('UPDATE') and WizardSilent then
    StartProgram('halyard.exe', SW_SHOWNORMAL);
  Log('Halyard {#AppVersion} is in ' + ExpandConstant('{app}') + '; the data folder was not touched.');
end;

procedure DeinitializeSetup;
begin
  if FilesWritten or (GetArrayLength(RenamedFrom) = 0) then
    Exit;
  Log('The install did not finish: putting the old programs back.');
  PutBackOldPrograms;
  if DaemonStopped then
    StartProgram('halyard-daemon.exe', SW_HIDE);
  if WindowStopped or ParamOn('UPDATE') then
    StartProgram('halyard.exe', SW_SHOWNORMAL);
end;

{ ---- Uninstall ---- }

function AskAboutArchive: Boolean;
var
  Form: TSetupForm;
  Intro, Warning: TNewStaticText;
  Box: TNewCheckBox;
  RemoveButton, CancelButton: TNewButton;
  W, Y: Integer;
  Again: Boolean;
begin
  Form := CreateCustomForm(ScaleX(440), ScaleY(200), False, True);
  try
    Form.Caption := CustomMessage('RemoveTitle');

    Intro := TNewStaticText.Create(Form);
    Intro.Parent := Form;
    Intro.Left := ScaleX(16);
    Intro.Top := ScaleY(16);
    Intro.Width := Form.ClientWidth - ScaleX(32);
    Intro.AutoSize := False;
    Intro.WordWrap := True;
    Intro.Caption := CustomMessage('RemoveText');
    Intro.Height := ScaleY(48);
    Intro.AdjustHeight;
    Y := Intro.Top + Intro.Height + ScaleY(16);

    Box := TNewCheckBox.Create(Form);
    Box.Parent := Form;
    Box.Left := ScaleX(16);
    Box.Top := Y;
    Box.Width := Form.ClientWidth - ScaleX(32);
    Box.Height := ScaleY(17);
    Box.Caption := CustomMessage('RemoveArchive');
    Box.Checked := False;
    Y := Box.Top + Box.Height + ScaleY(6);

    Warning := TNewStaticText.Create(Form);
    Warning.Parent := Form;
    Warning.Left := ScaleX(16 + 18);
    Warning.Top := Y;
    Warning.Width := Form.ClientWidth - ScaleX(32 + 18);
    Warning.AutoSize := False;
    Warning.WordWrap := True;
    Warning.Caption := CustomMessage('RemoveWarning');
    Warning.Height := ScaleY(32);
    Warning.AdjustHeight;
    Warning.Font.Style := [fsBold];
    Y := Warning.Top + Warning.Height + ScaleY(20);

    RemoveButton := TNewButton.Create(Form);
    RemoveButton.Parent := Form;
    RemoveButton.Caption := CustomMessage('RemoveButton');
    RemoveButton.ModalResult := mrOk;
    CancelButton := TNewButton.Create(Form);
    CancelButton.Parent := Form;
    CancelButton.Caption := SetupMessage(msgButtonCancel);
    CancelButton.ModalResult := mrCancel;
    CancelButton.Cancel := True;
    CancelButton.Default := True;
    W := Form.CalculateButtonWidth([RemoveButton.Caption, CancelButton.Caption]);
    Form.ClientHeight := Y + ScaleY(23 + 12);
    RemoveButton.SetBounds(Form.ClientWidth - ScaleX(16 + 6) - 2 * W, Y, W, ScaleY(23));
    CancelButton.SetBounds(Form.ClientWidth - ScaleX(16) - W, Y, W, ScaleY(23));

    Form.ActiveControl := CancelButton;
    Form.FlipAndCenterIfNeeded(False, nil, False);
    { Deleting the saved chats is asked once more in plain words, No being the default; No goes back to the box. }
    repeat
      Result := Form.ShowModal = mrOk;
      Again := Result and Box.Checked and
        (MsgBox(CustomMessage('RemoveSure'), mbConfirmation, MB_YESNO or MB_DEFBUTTON2) <> IDYES);
    until not Again;
    DeleteArchive := Result and Box.Checked;
  finally
    Form.Free;
  end;
end;

function InitializeUninstall: Boolean;
begin
  DeleteArchive := ParamOn('DELETEARCHIVE');
  if UninstallSilent then
    Result := True
  else
    Result := AskAboutArchive;
end;

{ DaemonRunsFrom reports whether a background program of this install still runs: a process whose name, or whose
  program file in the install folder, starts with halyard-daemon (also a renamed old copy). True when that cannot
  be checked. }
function DaemonRunsFrom(const Dir: String): Boolean;
var
  Locator, Service, Procs, P: Variant;
  I: Integer;
  Path, Name: String;
begin
  Result := False;
  try
    Locator := CreateOleObject('WbemScripting.SWbemLocator');
    Service := Locator.ConnectServer('.', 'root\CIMV2');
    Procs := Service.ExecQuery('SELECT Name, ExecutablePath FROM Win32_Process WHERE Name LIKE ''halyard-daemon%''');
    for I := 0 to Procs.Count - 1 do
    begin
      P := Procs.ItemIndex(I);
      Name := P.Name;
      if VarIsNull(P.ExecutablePath) then
      begin
        Log('A background program (' + Name + ') runs and its folder cannot be read.');
        Result := True;
        Continue;
      end;
      Path := P.ExecutablePath;
      if CompareText(Copy(Path, 1, Length(AddBackslash(Dir))), AddBackslash(Dir)) = 0 then
      begin
        Log('Halyard''s background program still runs: ' + Path);
        Result := True;
      end;
    end;
  except
    Log('Could not check whether Halyard''s background program still runs: ' + GetExceptionMessage);
    Result := True;
  end;
end;

{ DeleteNoLinks deletes what is inside Dir and never goes through a link: a junction or symbolic link inside it is
  removed itself, and what it points at stays. Returns False when something could not be deleted. }
function DeleteNoLinks(const Dir: String): Boolean;
var
  F: TFindRec;
  P: String;
  Ok: Boolean;
begin
  Result := True;
  if not FindFirst(AddBackslash(Dir) + '*', F) then
    Exit;
  try
    repeat
      if (F.Name = '.') or (F.Name = '..') then
        Continue;
      P := AddBackslash(Dir) + F.Name;
      if (F.Attributes and FileAttributeReparsePoint) <> 0 then
      begin
        if (F.Attributes and FILE_ATTRIBUTE_DIRECTORY) <> 0 then
          Ok := RemoveDir(P)
        else
          Ok := DeleteFile(P);
        Log('A link inside the archive was removed, not followed: ' + P);
      end else if (F.Attributes and FILE_ATTRIBUTE_DIRECTORY) <> 0 then
        Ok := DeleteNoLinks(P) and RemoveDir(P)
      else
        Ok := DeleteFile(P);
      if not Ok then
      begin
        Log('Could not delete ' + P);
        Result := False;
      end;
    until not FindNext(F);
  finally
    FindClose(F);
  end;
end;

{ IsHexId: 32 hexadecimal characters, as internal/keystore writes the install id. }
function IsHexId(const S: String): Boolean;
var
  I: Integer;
begin
  Result := Length(S) = 32;
  for I := 1 to Length(S) do
    if Pos(Lowercase(S[I]), '0123456789abcdef') = 0 then
      Result := False;
end;

function IsAscii(const S: String): Boolean;
var
  I: Integer;
begin
  Result := True;
  for I := 1 to Length(S) do
    if Ord(S[I]) > 127 then
      Result := False;
end;

procedure ForgetKey(const Id: String);
begin
  if CredDelete('halyard:store-' + Id, CredTypeGeneric, 0) then
    Log('Deleted the archive''s key from Windows Credential Manager (store-' + Id + ').')
  else
    Log('No archive key store-' + Id + ' in Windows Credential Manager (or it could not be deleted: ' +
      SysErrorMessage(DLLGetLastError) + ').');
end;

{ ForgetKeys deletes the archive's keys from Windows Credential Manager: the one named by data\install-id (read
  before data\ goes), and the older name, the first 16 hex digits of the SHA-256 of the data folder's path in
  lower case (internal/paths), worked out here only for a path of plain ASCII letters. }
procedure ForgetKeys(const Data, InstallId: String);
var
  Lower: String;
begin
  if InstallId <> '' then
    ForgetKey(InstallId);
  Lower := Lowercase(Data);
  if IsAscii(Lower) then
    ForgetKey(Copy(GetSHA256OfString(AnsiString(Lower)), 1, 16))
  else
    Log('The older key name is not worked out for a folder name with non-ASCII letters: left in Credential Manager if it is there.');
end;

{ RemoveArchive deletes the data folder of this install and its key: only a real folder named data, never through a
  link, and never while Halyard's background program from this install still runs (it holds the store). }
procedure RemoveArchive;
var
  Data, Id: String;
  Raw: AnsiString;
  F: TFindRec;
begin
  Data := AddBackslash(ExpandConstant('{app}')) + 'data';
  if not FindFirst(Data, F) then
  begin
    Log('No archive folder at ' + Data);
    Exit;
  end;
  FindClose(F);
  if ((F.Attributes and FILE_ATTRIBUTE_DIRECTORY) = 0) or ((F.Attributes and FileAttributeReparsePoint) <> 0) then
  begin
    Log('Not deleted, not a plain folder: ' + Data);
    Exit;
  end;
  if DaemonRunsFrom(ExpandConstant('{app}')) then
  begin
    Log('The archive was kept: Halyard''s background program did not end.');
    { The person answered Yes twice: say so, not only in the log (review-5 l1). }
    if not UninstallSilent then
      MsgBox(FmtMessage(CustomMessage('ArchiveKept'), [Data]), mbInformation, MB_OK);
    Exit;
  end;
  Id := '';
  if LoadStringFromFile(AddBackslash(Data) + 'install-id', Raw) then
  begin
    Id := Lowercase(Trim(String(Raw)));
    if not IsHexId(Id) then
    begin
      Log('The install id file is damaged; its key is not looked up.');
      Id := '';
    end;
  end;
  if DeleteNoLinks(Data) and RemoveDir(Data) then
    Log('Deleted the archive: ' + Data)
  else
  begin
    Log('Could not delete all of ' + Data);
    if not UninstallSilent then
      MsgBox(FmtMessage(CustomMessage('ArchivePartly'), [Data]), mbInformation, MB_OK);
  end;
  ForgetKeys(Data, Id);
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Code: Integer;
  Mcp: String;
begin
  if CurUninstallStep = usUninstall then
  begin
    StopHalyard;
    if Exec(AddBackslash(BinDir) + 'halyard.exe', 'uninstall --quiet', BinDir, SW_HIDE, ewWaitUntilTerminated, Code) then
      Log('halyard.exe uninstall: exit ' + IntToStr(Code))
    else
      Log('Could not run halyard.exe uninstall: ' + SysErrorMessage(Code));
    { The start task is gone now; it may have started the background program once more since the first call. }
    StopHalyard;
    { An AI app may still run halyard-mcp.exe: it cannot be deleted then, only renamed; it goes on a later run. }
    Mcp := AddBackslash(BinDir) + 'halyard-mcp.exe';
    if FileExists(Mcp) and not DeleteFile(Mcp) then
      RenameFile(Mcp, Mcp + '.old-' + Stamp);
  end else if CurUninstallStep = usPostUninstall then
  begin
    RemoveOldCopies(BinDir);
    RemoveOldCopies(ExpandConstant('{app}'));
    if DeleteArchive then
      RemoveArchive
    else
      Log('The archive was kept.');
    RemoveDir(BinDir);
    RemoveDir(ExpandConstant('{app}'));
  end;
end;
