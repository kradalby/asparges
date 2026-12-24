port module Page.Editor exposing (Action(..), Field(..), Model, Msg(..), Out(..), Request(..), applyPhotosOut, eventId, init, isDirty, leave, nextRequest, sent, subscriptions, update, view)

{-| "Endre arrangement": the form, the crop dialog and the live preview. The
preview is the server's own rendering of the unsaved form, so what she sees
is what the site will show.
-}

import Api exposing (Event, Photo, PhotoRef, Problem, Rect)
import Browser.Dom as Dom
import Crop
import Dict exposing (Dict)
import Form exposing (Form)
import Html exposing (Html, a, div, iframe, img, label, li, node, p, span, text, ul)
import Html.Attributes as A exposing (attribute, class, style)
import Html.Events exposing (on, onClick, onInput)
import Html.Keyed as Keyed
import Json.Decode as D
import Json.Encode as E
import Photos
import Process
import Route
import Task
import Text
import Ui
import Venue


{-| Keeps a copy of unsaved text in this browser under the editor's address,
or, given none, throws it away: a tab can go away without asking, and on an
iPad it does.
-}
port keepCopy : ( String, Maybe String ) -> Cmd msg


{-| Asks for the copy under an address; gotCopy answers.
-}
port readCopy : String -> Cmd msg


port gotCopy : (Maybe String -> msg) -> Sub msg


type alias Model =
    { id : Maybe Int
    , event : Maybe Event
    , loading : Loading
    , saved : Form
    , form : Form

    -- What her photo words are made from: each photo as last stored, or as
    -- it came when chosen or taken from a question since. Save and preview
    -- send a photo by id alone while its words are still these.
    , madeFrom : List PhotoRef

    -- The body textarea is seeded once per load (see view); a new key gives
    -- a fresh one when the text is replaced from outside.
    , bodyKey : Int
    , photos : Photos.Model
    , problems : List Problem
    , problemsFor : Action
    , busy : Maybe Action
    , sending : Form
    , result : Maybe Action
    , failure : Maybe ( Action, Api.Error )
    , conflict : Maybe Conflict

    -- «Lagre min versjon» found the event published or hidden by someone
    -- else, so nothing was saved; see KeepMine.
    , statusChanged : Bool

    -- Someone else deleted the event; see deleted.
    , deleted : Bool
    , crop : Maybe CropDialog

    -- The address this editor has a copy under, which it throws away once
    -- nothing is unsaved. Another tab's copy is left alone.
    , kept : Maybe String
    , offer : Maybe Offer
    , preview : Preview
    , announce : String
    }


type Loading
    = Loading
    | LoadFailed Api.Error
    | Ready


type Action
    = SaveDraft
    | SaveLive
    | Publish
    | Unpublish


type alias CropDialog =
    { photoId : Int
    , kind : String
    , rects : Dict String Rect

    -- The crops as the dialog opened: only those she moved are sent, so a
    -- kind someone else cropped meanwhile keeps their crop.
    , opened : Dict String Rect
    , saving : Bool
    , error : Maybe Api.Error
    }


type alias Preview =
    { device : String
    , view : String
    , html : Maybe String
    , waiting : Bool
    , failed : Bool
    , seq : Int
    }


{-| A save refused because someone else saved first: the event as stored
now (none while it is new), and each photo whose description or credit they
changed (none when only the event itself was changed).
-}
type alias Conflict =
    { action : Action, current : Maybe Event, photos : List Photo }


{-| Text an earlier tab left unsaved, and the event's version it was written
on. Until it is answered, the copy is not touched.
-}
type alias Offer =
    { version : Int, form : Form, error : Maybe Api.Error }


type Out
    = Created Int
    | Leave


init : Maybe Int -> ( Model, Cmd Msg )
init id =
    let
        ( photos, photosCmd ) =
            Photos.init

        model =
            { id = id
            , event = Nothing
            , loading =
                if id == Nothing then
                    Ready

                else
                    Loading
            , saved = Form.empty
            , form = Form.empty
            , madeFrom = []
            , bodyKey = 0
            , photos = photos
            , problems = []
            , problemsFor = SaveDraft
            , busy = Nothing
            , sending = Form.empty
            , result = Nothing
            , failure = Nothing
            , conflict = Nothing
            , statusChanged = False
            , deleted = False
            , crop = Nothing
            , kept = Nothing
            , offer = Nothing
            , preview = { device = "mobil", view = "page", html = Nothing, waiting = False, failed = False, seq = 0 }
            , announce = ""
            }
    in
    case id of
        Just i ->
            ( model, Cmd.batch [ Api.getEvent i Loaded, Cmd.map PhotosMsg photosCmd ] )

        Nothing ->
            schedulePreview ( model, Cmd.batch [ Cmd.map PhotosMsg photosCmd, readCopy (address model) ] )


eventId : Model -> Maybe Int
eventId =
    .id


{-| Unsaved typing, a photo or a moved crop that leaving would lose. Also
a form changed since the save in flight: typed back to what is stored, it
looks saved while the older text is about to be.
-}
isDirty : Model -> Bool
isDirty model =
    changed model.form model.saved
        || (model.busy /= Nothing && model.form /= model.sending)
        || Photos.unsaved model.photos
        || (Maybe.map (\c -> c.rects /= c.opened) model.crop == Just True)


{-| The event's own fields are changed, whatever its photos' words are.
-}
eventChanged : Model -> Bool
eventChanged model =
    changed (Form.takeRefs model.madeFrom model.form) (Form.takeRefs model.madeFrom model.saved)


{-| The forms would store different things: an empty date row is not sent,
so it is no change to save.
-}
changed : Form -> Form -> Bool
changed a b =
    Form.toInput 0 [] a /= Form.toInput 0 [] b


status : Model -> String
status model =
    model.event |> Maybe.map .status |> Maybe.withDefault "draft"



-- UPDATE


type Field
    = Title
    | Slug
    | Start
    | StartTime
    | End
    | EndTime
    | Summary
    | Body
    | PriceText
    | TicketUrl
    | MenuLabel


type Msg
    = Loaded (Result Api.Error Event)
    | GotCopy (Maybe String)
    | BringBack
    | BroughtBack (Result Api.Error (List Photo))
    | ThrowAway
    | RetryLoad
    | Set Field String
    | SetMenu Bool
    | SetCancelled Bool
    | AddDate
    | SetDate Int String
    | RemoveDate Int
    | SetAlt Int String
    | SetCaption Int String
    | SetPhotographer Int (Maybe Int)
    | RemoveMain
    | RemovePoster
    | RemoveExtra Int
    | MoveExtra Int Int
    | PhotosMsg Photos.Msg
    | Run Action
    | Saved Action (Result Api.Error Event)
    | Done Action (Result Api.Error Event)
    | KeepMine
    | TakeTheirs
    | CloseConflict
    | FocusField String
    | OpenCrop
    | CropKind String
    | GotCrop String Rect
    | CropNudge Int Int
    | CropResize Float
    | SaveCrop
    | CropSaved (Result Api.Error Photo)
    | CloseCrop
    | PreviewDue Int
    | GotPreview Int (Result Api.Error String)
    | SetDevice String
    | SetView String
    | RetryPreview
    | ShowPreview
    | Hidden
    | LeaveDeleted
    | Ignored


update : Msg -> Model -> ( Model, Cmd Msg, Maybe Out )
update msg model =
    case msg of
        Loaded (Ok e) ->
            let
                m =
                    load e { model | loading = Ready }
            in
            schedulePreview ( m, readCopy (address m) ) |> noOut

        Loaded (Err e) ->
            ( { model | loading = LoadFailed e }, Cmd.none, Nothing )

        RetryLoad ->
            ( { model | loading = Loading }, model.id |> Maybe.map (\i -> Api.getEvent i Loaded) |> Maybe.withDefault Cmd.none, Nothing )

        GotCopy Nothing ->
            ( model, Cmd.none, Nothing )

        GotCopy (Just copy) ->
            let
                -- One that cannot be read, or says only what is stored, is
                -- thrown away.
                offer =
                    D.decodeString (D.map2 (\v f -> Offer v f Nothing) (D.field "version" D.int) Form.decoder) copy
                        |> Result.toMaybe
                        |> Maybe.andThen
                            (\o ->
                                if List.isEmpty (missingPhotos o model) && not (changed (resolved o model) model.saved) then
                                    Nothing

                                else
                                    Just o
                            )
            in
            keep { model | offer = offer, kept = Just (address model) } |> noOut

        BringBack ->
            case model.offer of
                Just o ->
                    -- A photo chosen but never saved is not in the event.
                    ( model, Api.getPhotos (missingPhotos o model) BroughtBack, Nothing )

                Nothing ->
                    ( model, Cmd.none, Nothing )

        BroughtBack (Ok photos) ->
            case model.offer of
                Just o ->
                    let
                        known =
                            { model
                                | offer = Nothing
                                , madeFrom = Form.madeFrom photos model.madeFrom
                                , photos = Photos.add photos model.photos
                                , bodyKey = model.bodyKey + 1
                                , announce = Text.broughtBack
                            }

                        m =
                            { known | form = resolved o known }
                    in
                    schedulePreview
                        ( if eventChanged m then
                            -- Saved by someone else since, the event meets the
                            -- next save as a conflict, as in a tab never closed.
                            { m | event = Maybe.map (\e -> { e | version = o.version }) m.event }

                          else
                            m
                        , Cmd.none
                        )
                        |> noOut

                Nothing ->
                    ( model, Cmd.none, Nothing )

        BroughtBack (Err e) ->
            ( { model | offer = Maybe.map (\o -> { o | error = Just e }) model.offer }, Cmd.none, Nothing )

        ThrowAway ->
            keep { model | offer = Nothing } |> noOut

        Set f s ->
            edit (setField f s) model

        SetMenu b ->
            edit (\form -> { form | showInMenu = b }) model

        SetCancelled b ->
            edit (\form -> { form | cancelled = b }) model

        AddDate ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | extraDates = form.extraDates ++ [ "" ] }) model
            in
            ( m, Cmd.batch [ cmd, focus ("ekstra-dato-" ++ String.fromInt (List.length model.form.extraDates)) ], out )

        SetDate i s ->
            edit (\form -> { form | extraDates = Form.setAt i s form.extraDates }) model

        RemoveDate i ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | extraDates = Form.removeAt i form.extraDates }) model
            in
            ( m, Cmd.batch [ cmd, focus "legg-til-dato" ], out )

        SetAlt id s ->
            edit (mapRef id (\r -> { r | alt = s })) model

        SetCaption id s ->
            edit (mapRef id (\r -> { r | caption = s })) model

        SetPhotographer id ph ->
            edit (mapRef id (\r -> { r | photographerId = ph })) model

        RemoveMain ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | mainPhoto = Nothing }) model
            in
            ( { m | announce = "Bildet er tatt bort fra arrangementet." }, Cmd.batch [ cmd, focus "hovedbilde" ], out )

        RemovePoster ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | poster = Nothing }) model
            in
            ( { m | announce = "Plakaten er tatt bort fra arrangementet." }, Cmd.batch [ cmd, focus "plakat" ], out )

        RemoveExtra i ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | extraPhotos = Form.removeAt i form.extraPhotos }) model
            in
            ( { m | announce = "Bildet er tatt bort." }, Cmd.batch [ cmd, focus "flere-bilder" ], out )

        MoveExtra i d ->
            let
                ( m, cmd, out ) =
                    edit (\form -> { form | extraPhotos = Form.move i d form.extraPhotos }) model
            in
            ( { m | announce = Text.movedTo (clamp 1 (List.length model.form.extraPhotos) (i + d + 1)) }
            , Cmd.batch [ cmd, focus (Ui.movedFocus (List.length model.form.extraPhotos) (i + d) d) ]
            , out
            )

        PhotosMsg pm ->
            let
                ( photos, cmd, outs ) =
                    Photos.update pm model.photos

                -- The preview draws only sizes that exist, so it is drawn
                -- again once a photo in it has them all.
                done =
                    List.any (\p -> p.status.state /= Api.Ready && Maybe.map (.status >> .state) (Photos.get p.id photos) == Just Api.Ready) (formPhotos model)

                ( m, c, o ) =
                    List.foldl applyPhotosOut ( { model | photos = photos }, Cmd.map PhotosMsg cmd, Nothing ) outs
            in
            if done then
                schedulePreview ( m, c ) |> withOut o

            else
                ( m, c, o )

        Run action ->
            if held action model then
                ( model, Cmd.none, Nothing )

            else
                run action { model | result = Nothing, failure = Nothing, conflict = Nothing, statusChanged = False }

        Saved action (Ok e) ->
            let
                ( m, kept ) =
                    keep (afterSave e model)
            in
            if action == Publish then
                ( m, Cmd.batch [ kept, Api.publish e.id e.version (Done action) ], created model e )

            else
                ( finish action m, kept ) |> schedulePreview |> withOut (created model e)

        Saved action (Err e) ->
            failed action e model

        Done action (Ok e) ->
            let
                m =
                    afterSave e model
            in
            if action == Unpublish && m.form /= m.saved then
                -- Hidden first, so her edits are saved to a draft and never
                -- shown on the live page on the way.
                run SaveDraft m

            else
                keep (finish action m) |> schedulePreview |> noOut

        Done action (Err e) ->
            failed action e model

        KeepMine ->
            case model.conflict of
                Just c ->
                    if held c.action model then
                        ( model, Cmd.none, Nothing )

                    else if eventChangedToo c model then
                        ( { model | form = Form.withVersions c.photos model.form, conflict = Just { c | photos = [] } }, Cmd.none, Nothing )

                    else
                        keepMine c model

                Nothing ->
                    ( model, Cmd.none, Nothing )

        CloseConflict ->
            -- Neither: her text stays, unsaved, and the next save asks again.
            ( { model | conflict = Nothing }, Cmd.none, Nothing )

        TakeTheirs ->
            case model.conflict of
                Just c ->
                    if held c.action model then
                        ( model, Cmd.none, Nothing )

                    else
                        case ( c.current, c.photos ) of
                            ( Just current, [] ) ->
                                schedulePreview ( load current { model | conflict = Nothing, announce = Text.tookTheirs }, Cmd.none ) |> noOut

                            _ ->
                                let
                                    m =
                                        { model | form = Form.takePhotos c.photos model.form, madeFrom = Form.madeFrom c.photos model.madeFrom, photos = Photos.add c.photos model.photos }
                                in
                                if eventChangedToo c model then
                                    ( { m | conflict = Just { c | photos = [] } }, Cmd.none, Nothing )

                                else
                                    -- Only those photos' words are theirs; the rest
                                    -- of what she wrote is saved as she meant to.
                                    run c.action (adopt c m)

                Nothing ->
                    ( model, Cmd.none, Nothing )

        FocusField id ->
            ( model, focus id, Nothing )

        OpenCrop ->
            case model.form.mainPhoto |> Maybe.andThen (\r -> Photos.get r.id model.photos) of
                Just photo ->
                    case usableKinds photo of
                        first :: _ ->
                            ( { model | crop = Just { photoId = photo.id, kind = first.key, rects = photo.crops, opened = photo.crops, saving = False, error = Nothing } }, Cmd.none, Nothing )

                        [] ->
                            ( model, Cmd.none, Nothing )

                Nothing ->
                    ( model, Cmd.none, Nothing )

        CropKind k ->
            ( mapCrop (\c -> { c | kind = k }) model, Cmd.none, Nothing )

        GotCrop k r ->
            ( editCrop (\c -> { c | rects = Dict.insert k r c.rects }) model, Cmd.none, Nothing )

        CropNudge dx dy ->
            ( mapCropRect (\_ size -> Crop.nudge size dx dy) model, Cmd.none, Nothing )

        CropResize f ->
            ( mapCropRect (\kind size -> Crop.resize kind size f) model, Cmd.none, Nothing )

        SaveCrop ->
            case model.crop of
                Just c ->
                    let
                        moved =
                            Dict.filter (\k r -> Dict.get k c.opened /= Just r) c.rects
                    in
                    if Dict.isEmpty moved then
                        update CloseCrop model

                    else
                        ( mapCrop (\x -> { x | saving = True, error = Nothing }) model, Api.saveCrops c.photoId moved CropSaved, Nothing )

                Nothing ->
                    ( model, Cmd.none, Nothing )

        CropSaved (Ok photo) ->
            schedulePreview
                ( { model
                    | crop = Nothing
                    , photos = Photos.add [ photo ] model.photos
                    , announce = "Beskjæringen er lagret."
                  }
                , focus "beskjaer"
                )
                |> noOut

        CropSaved (Err e) ->
            ( mapCrop (\c -> { c | saving = False, error = Just e }) model, Cmd.none, Nothing )

        CloseCrop ->
            if Maybe.map .saving model.crop == Just True then
                -- Its answer closes it; a dialog opened before then would
                -- take the answer as its own.
                ( model, Cmd.none, Nothing )

            else
                ( { model | crop = Nothing }, focus "beskjaer", Nothing )

        PreviewDue seq ->
            if seq == model.preview.seq then
                keep model |> Tuple.mapSecond (\c -> Cmd.batch [ c, requestPreview model ]) |> noOut

            else
                ( model, Cmd.none, Nothing )

        GotPreview seq result ->
            if seq /= model.preview.seq then
                ( model, Cmd.none, Nothing )

            else
                let
                    pv =
                        model.preview
                in
                case result of
                    Ok html ->
                        ( { model | preview = { pv | html = Just html, waiting = False, failed = False } }, Cmd.none, Nothing )

                    Err e ->
                        if Api.gone e && not model.deleted then
                            schedulePreview ( deleted model, Cmd.none ) |> noOut

                        else
                            ( { model | preview = { pv | waiting = False, failed = True } }, Cmd.none, Nothing )

        SetDevice d ->
            let
                pv =
                    model.preview
            in
            ( { model | preview = { pv | device = d } }, Cmd.none, Nothing )

        SetView v ->
            let
                pv =
                    model.preview
            in
            schedulePreview ( { model | preview = { pv | view = v, html = Nothing } }, Cmd.none ) |> noOut

        RetryPreview ->
            schedulePreview ( model, Cmd.none ) |> noOut

        ShowPreview ->
            ( model
            , Dom.getElement "forhandsvisning"
                |> Task.andThen (\el -> Dom.setViewport 0 el.element.y)
                |> Task.attempt (\_ -> Ignored)
            , Nothing
            )

        Hidden ->
            let
                ( safe, copied ) =
                    keep model
            in
            -- Only a draft: saving a published event would put half-done
            -- changes on the live page. Not while she has to choose again
            -- either: the event is not what her text was meant for. A new
            -- event waits in the browser: one made as the tab closes would
            -- be made once more from the copy.
            if model.id /= Nothing && eventChanged model && model.busy == Nothing && model.conflict == Nothing && not model.statusChanged && not model.deleted && status model /= "published" then
                let
                    -- Her words for a photo change it on every page it is
                    -- on, live ones and the gallery too, so they wait for
                    -- her own save; only the event's own fields are saved.
                    ( m, cmd, out ) =
                        run SaveDraft { safe | form = Form.takeRefs model.madeFrom model.form, result = Nothing, failure = Nothing }
                in
                ( { m | form = model.form }, Cmd.batch [ copied, cmd ], out )

            else
                ( safe, copied, Nothing )

        LeaveDeleted ->
            ( model, Cmd.none, Just Leave )

        Ignored ->
            ( model, Cmd.none, Nothing )


noOut : ( Model, Cmd Msg ) -> ( Model, Cmd Msg, Maybe Out )
noOut ( m, c ) =
    ( m, c, Nothing )


withOut : Maybe Out -> ( Model, Cmd Msg ) -> ( Model, Cmd Msg, Maybe Out )
withOut out ( m, c ) =
    ( m, c, out )


created : Model -> Event -> Maybe Out
created model e =
    if model.id == Nothing then
        Just (Created e.id)

    else
        Nothing


address : Model -> String
address model =
    model.id |> Maybe.map Route.EditEvent |> Maybe.withDefault Route.NewEvent |> Route.toString


{-| Brings the copy in the browser in step with the form: written while
anything typed is unsaved, thrown away once nothing is.
-}
keep : Model -> ( Model, Cmd Msg )
keep model =
    let
        now =
            if changed model.form model.saved then
                Just (address model)

            else
                Nothing

        drop =
            if model.kept == now then
                Nothing

            else
                Maybe.map (\a -> ( a, Nothing )) model.kept

        write =
            Maybe.map (\a -> ( a, Just (E.encode 0 (Api.encodeEventInput (sent { model | sending = model.form }))) )) now
    in
    if model.offer == Nothing then
        ( { model | kept = now }, List.filterMap identity [ drop, write ] |> List.map keepCopy |> Cmd.batch )

    else
        ( model, Cmd.none )


{-| Leaving with unsaved text was her choice, so its copy goes too. An offer
she has not answered stays for the next time.
-}
leave : Model -> Cmd Msg
leave model =
    keep { model | form = model.saved } |> Tuple.second


resolved : Offer -> Model -> Form
resolved o model =
    Form.resolve model.madeFrom o.form |> withAddress model.event


missingPhotos : Offer -> Model -> List Int
missingPhotos o model =
    Form.refsOf o.form |> List.map .id |> List.filter (\id -> Photos.get id model.photos == Nothing)


{-| A form change: keep it, and ask for a fresh preview once typing pauses.
-}
edit : (Form -> Form) -> Model -> ( Model, Cmd Msg, Maybe Out )
edit f model =
    schedulePreview ( { model | form = f model.form, result = Nothing }, Cmd.none ) |> noOut


schedulePreview : ( Model, Cmd Msg ) -> ( Model, Cmd Msg )
schedulePreview ( model, cmd ) =
    let
        pv =
            model.preview

        seq =
            pv.seq + 1
    in
    ( { model | preview = { pv | seq = seq, waiting = True } }
    , Cmd.batch [ cmd, Process.sleep 600 |> Task.perform (\_ -> PreviewDue seq) ]
    )


requestPreview : Model -> Cmd Msg
requestPreview model =
    Api.preview model.preview.view
        (if model.deleted then
            Nothing

         else
            model.id
        )
        (Form.toInput 0 model.madeFrom model.form)
        (GotPreview model.preview.seq)


{-| The model answering to the event a conflict says is stored now, or,
when it names none (a new event), to the one she has.
-}
adopt : Conflict -> Model -> Model
adopt c model =
    case c.current of
        Just e ->
            { model | event = Just e, saved = Form.fromEvent e, madeFrom = Form.madeFrom (eventPhotos e) model.madeFrom, photos = Photos.add (eventPhotos e) model.photos, conflict = Nothing }

        Nothing ->
            { model | conflict = Nothing }


keepMine : Conflict -> Model -> ( Model, Cmd Msg, Maybe Out )
keepMine c model =
    let
        -- Only the photos the question named are hers over theirs; another
        -- photo changed elsewhere must still meet her save as a conflict.
        -- Her words are measured against what they were made from before
        -- adopting moves that on, photos added since the save included.
        adopted =
            adopt c model

        m =
            { adopted
                | form =
                    model.form
                        |> Form.rebasePhotos { base = Form.takeRefs model.madeFrom model.form, stored = adopted.saved }
                        |> Form.withVersions c.photos
                        |> withAddress adopted.event
            }
    in
    if status m /= status model then
        -- Her action was meant for the event as it was: a draft saved now
        -- would go live, or the reverse. She chooses again with the buttons
        -- for what it is now.
        ( { m | statusChanged = True, announce = Text.statusChanged (status m) }, Cmd.none, Nothing )

    else
        -- Theirs is what is stored now, so hers must be saved over it before
        -- a publish, even if she typed nothing.
        run c.action m


{-| A photo question whose answer came with a newer event: someone saved
the event between her write and the answer. Her choice for the photos
settles only them; the event's question is asked next, so the save never
puts her event over theirs, or on the live page, unasked.
-}
eventChangedToo : Conflict -> Model -> Bool
eventChangedToo c model =
    not (List.isEmpty c.photos) && Maybe.map .version c.current /= Maybe.map .version model.event


load : Event -> Model -> Model
load e model =
    let
        form =
            Form.fromEvent e
    in
    { model
        | id = Just e.id
        , event = Just e
        , saved = form
        , form = form
        , madeFrom = Form.madeFrom (eventPhotos e) model.madeFrom
        , bodyKey = model.bodyKey + 1
        , photos = Photos.add (eventPhotos e) model.photos
        , problems = []
        , statusChanged = False
    }


afterSave : Event -> Model -> Model
afterSave e model =
    let
        stored =
            Form.fromEvent e

        form =
            Form.afterSave { sent = model.sending, current = model.form, stored = stored }
                |> withAddress (Just e)
    in
    { model
        | id = Just e.id
        , event = Just e
        , saved = stored
        , form = form
        , madeFrom = Form.madeFrom (eventPhotos e) model.madeFrom
        , bodyKey =
            if form.body /= model.form.body then
                model.bodyKey + 1

            else
                model.bodyKey
        , photos = Photos.add (eventPhotos e) model.photos
    }


{-| Once published, the address is fixed and its field gone, so the form
takes it as stored: one she typed before could never be saved, nor seen to
be why.
-}
withAddress : Maybe Event -> Form -> Form
withAddress event form =
    case event of
        Just e ->
            if e.slugFrozen then
                { form | slug = e.slug }

            else
                form

        Nothing ->
            form


{-| The first request of an action: for a publish, a save when there is
anything to save, then the publish. A hide goes first, so edits waiting to
be saved go to the draft (see Done) and never to the live page.
-}
type Request
    = Create
    | Update Int
    | PublishOnly Int
    | UnpublishOnly Int


nextRequest : Action -> Model -> Request
nextRequest action model =
    case ( model.id, action, model.form == model.saved ) of
        ( Nothing, _, _ ) ->
            Create

        ( Just id, Publish, True ) ->
            PublishOnly id

        ( Just id, Unpublish, _ ) ->
            UnpublishOnly id

        ( Just id, _, _ ) ->
            Update id


run : Action -> Model -> ( Model, Cmd Msg, Maybe Out )
run action model =
    let
        version =
            model.event |> Maybe.map .version |> Maybe.withDefault 0

        busy sending =
            { model | busy = Just action, sending = sending, announce = busyText action }
    in
    case nextRequest action model of
        Create ->
            ( busy model.form, Api.createEvent (sent (busy model.form)) (Saved action), Nothing )

        Update id ->
            ( busy model.form, Api.updateEvent id (sent (busy model.form)) (Saved action), Nothing )

        PublishOnly id ->
            ( busy model.saved, Api.publish id version (Done action), Nothing )

        UnpublishOnly id ->
            ( busy model.saved, Api.unpublish id version (Done action), Nothing )


{-| The body of the save in flight.
-}
sent : Model -> Api.EventInput
sent model =
    Form.toInput
        (model.event |> Maybe.map .version |> Maybe.withDefault 0)
        model.madeFrom
        model.sending


{-| The action cannot be sent now: another is out, the event is gone, or it
waits for a photo (see waitsForPhoto).
-}
held : Action -> Model -> Bool
held action model =
    model.busy /= Nothing || model.deleted || waitsForPhoto action model


{-| A photo she chose is still on its way: a save now would store, or put
on the live page, the one it replaces. Hiding shows no photo, so it does not
wait.
-}
waitsForPhoto : Action -> Model -> Bool
waitsForPhoto action model =
    action /= Unpublish && List.any (\slot -> Photos.arriving slot model.photos) [ Photos.Main, Photos.Extra, Photos.Poster ]


busyText : Action -> String
busyText action =
    case action of
        Publish ->
            "Publiserer …"

        Unpublish ->
            "Gjør om til kladd …"

        _ ->
            "Lagrer …"


finish : Action -> Model -> Model
finish action model =
    { model
        | busy = Nothing
        , problems = []
        , result = Just action
        , announce = doneText action model
    }


doneText : Action -> Model -> String
doneText action model =
    case action of
        SaveDraft ->
            "Kladden er lagret. Den vises ikke på nettsiden."
                ++ (if Form.takeRefs model.madeFrom model.form /= model.form then
                        " " ++ Text.photoWordsUnsaved

                    else
                        ""
                   )

        SaveLive ->
            "Endringene er lagret og vises på nettsiden."

        Publish ->
            "Publisert! Arrangementet er nå på nettsiden."
                ++ (if photosPending model then
                        " Noen bilder klargjøres fortsatt. De kommer på plass på nettsiden av seg selv om litt."

                    else
                        ""
                   )

        Unpublish ->
            "Arrangementet er gjort om til kladd og vises ikke lenger på nettsiden."


failed : Action -> Api.Error -> Model -> ( Model, Cmd Msg, Maybe Out )
failed action e model =
    let
        m =
            { model | busy = Nothing, announce = "" }
    in
    case e of
        Api.Problems ps ->
            if Api.gone e then
                ( deleted m, focus "slettet", Nothing )

            else
                ( { m | problems = ps, problemsFor = action }, focus "feil-oppsummering", Nothing )

        Api.Conflict current photos ->
            ( { m | conflict = Just { action = action, current = current, photos = photos } }, Cmd.none, Nothing )

        _ ->
            ( { m | failure = Just ( action, e ) }, focus "lagre-feil", Nothing )


{-| Someone else deleted the event. Nothing can be saved to it, and making
it anew would undo their delete, so nothing is sent; her text stays for her
to copy. It still counts as unsaved, so leaving any other way asks first: the
notice's own button is the way out she takes having read why.
-}
deleted : Model -> Model
deleted model =
    { model | deleted = True, busy = Nothing, problems = [], failure = Nothing, conflict = Nothing, result = Nothing }


applyPhotosOut : Photos.Out -> ( Model, Cmd Msg, Maybe Out ) -> ( Model, Cmd Msg, Maybe Out )
applyPhotosOut out ( model, cmd, o ) =
    let
        place slot r f =
            case slot of
                Photos.Main ->
                    { f | mainPhoto = Just r }

                Photos.Poster ->
                    { f | poster = Just r }

                _ ->
                    if List.any (\x -> x.id == r.id) f.extraPhotos then
                        f

                    else
                        { f | extraPhotos = f.extraPhotos ++ [ r ] }

        ( m, c, _ ) =
            case out of
                Photos.Added slot p ->
                    let
                        -- A file chosen again is a photo the form has: it
                        -- keeps her words, and what they were made from.
                        ( r, joined ) =
                            case Form.refTo p.id model.form of
                                Just mine ->
                                    ( mine, model )

                                Nothing ->
                                    ( Form.ref p, { model | madeFrom = Form.madeFrom [ p ] model.madeFrom } )
                    in
                    edit (place slot r) joined

                Photos.Credit id ph ->
                    edit (mapRef id (\r -> { r | photographerId = ph })) model
    in
    ( m, Cmd.batch [ cmd, c ], o )


mapRef : Int -> (PhotoRef -> PhotoRef) -> Form -> Form
mapRef id f =
    Form.mapRefs
        (\r ->
            if r.id == id then
                f r

            else
                r
        )


setField : Field -> String -> Form -> Form
setField f s form =
    case f of
        Title ->
            { form | title = s }

        Slug ->
            { form | slug = s }

        Start ->
            { form | start = s }

        StartTime ->
            { form | startTime = s }

        End ->
            { form | end = s }

        EndTime ->
            { form | endTime = s }

        Summary ->
            { form | summary = s }

        Body ->
            { form | body = s }

        PriceText ->
            { form | priceText = s }

        TicketUrl ->
            { form | ticketUrl = s }

        MenuLabel ->
            { form | menuLabel = s }


mapCrop : (CropDialog -> CropDialog) -> Model -> Model
mapCrop f model =
    { model | crop = Maybe.map f model.crop }


{-| A change to the frames, refused while «Bruk» is out: it sends them as
they were.
-}
editCrop : (CropDialog -> CropDialog) -> Model -> Model
editCrop f =
    mapCrop
        (\c ->
            if c.saving then
                c

            else
                f c
        )


mapCropRect : (Crop.Kind -> Crop.Size -> Rect -> Rect) -> Model -> Model
mapCropRect f model =
    editCrop
        (\c ->
            case ( Photos.get c.photoId model.photos, Dict.get c.kind c.rects ) of
                ( Just photo, Just r ) ->
                    { c | rects = Dict.insert c.kind (f (Crop.find photo.quality c.kind) { width = photo.width, height = photo.height } r) c.rects }

                _ ->
                    c
        )
        model


focus : String -> Cmd Msg
focus =
    Ui.focus Ignored


photosPending : Model -> Bool
photosPending model =
    formPhotos model |> List.any Photos.isPending


eventPhotos : Event -> List Photo
eventPhotos e =
    List.filterMap identity [ e.mainPhoto, e.poster ] ++ e.extraPhotos


formPhotos : Model -> List Photo
formPhotos model =
    Form.refsOf model.form
        |> List.filterMap (\r -> Photos.get r.id model.photos)


subscriptions : Model -> Sub Msg
subscriptions model =
    Sub.batch [ Sub.map PhotosMsg (Photos.subscriptions model.photos), gotCopy GotCopy ]



-- VIEW


{-| siteUrl is where the public site is (Api.Me), for the page's address.
-}
view : String -> Model -> Html Msg
view siteUrl model =
    case model.loading of
        Loading ->
            Ui.spinnerText "Henter arrangementet …"

        LoadFailed e ->
            Ui.notice "error"
                [ p [ attribute "role" "alert" ] [ text ("Klarte ikke å hente arrangementet. " ++ Text.error e) ]
                , div [ class "flex flex-wrap gap-3" ]
                    [ Ui.primaryButton [] RetryLoad "Prøv igjen"
                    , a [ Route.href Route.Overview, class "inline-flex items-center min-h-12 font-bold underline" ] [ text "Tilbake til arrangementene" ]
                    ]
                ]

        Ready ->
            div [ class "flex flex-col gap-6" ]
                [ actionBar model
                , Ui.liveRegion model.announce
                , Photos.liveRegion model.photos
                , div [ class "grid gap-8 grid-cols-[minmax(0,1fr)] lg:grid-cols-[minmax(0,1fr)_minmax(0,30rem)] items-start" ]
                    [ div [ class "flex flex-col gap-5 min-w-0" ]
                        (div [ class "lg:hidden" ] [ Ui.secondaryButton [] ShowPreview "Se hvordan det blir" ]
                            :: messages model
                            ++ formView siteUrl model
                        )
                    , previewView model
                    ]
                , mobileBar model
                , cropDialog model
                , conflictDialog model
                , offerDialog model
                , Photos.dialog PhotosMsg model.photos
                ]


actionBar : Model -> Html Msg
actionBar model =
    div [ class "flex flex-wrap gap-3 items-center justify-between md:sticky md:top-0 z-10 bg-white/95 border border-brown rounded-xl p-3 md:p-4" ]
        [ div [ class "flex flex-wrap gap-3 items-center" ]
            [ a [ Route.href Route.Overview, class "inline-flex items-center gap-2 min-h-11 px-2 font-bold underline underline-offset-4 focus-visible:outline-3 focus-visible:outline-sort" ]
                [ span [ attribute "aria-hidden" "true" ] [ text "←" ], text "Arrangementer" ]
            , if status model == "published" then
                Ui.badge "published" "Publisert – vises på nettsiden"

              else
                Ui.badge "draft" "Kladd – vises ikke på nettsiden"
            , if isDirty model then
                span [ class "text-sort/70" ] [ text "Ikke lagret" ]

              else
                text ""
            ]
        , div [ class "hidden md:flex flex-wrap gap-3 items-center" ] (actionButtons model)
        ]


mobileBar : Model -> Html Msg
mobileBar model =
    div [ class "md:hidden sticky bottom-0 z-20 -mx-4 bg-white border-t border-brown p-3 grid grid-cols-2 gap-3" ]
        (actionButtons model)


actionButtons : Model -> List (Html Msg)
actionButtons model =
    let
        disabled action =
            A.disabled (held action model)

        label action idle =
            if model.busy == Just action then
                busyText action

            else
                idle

        -- The main button says why both wait, where she looks for it.
        mainLabel action idle =
            if model.busy == Nothing && not model.deleted && waitsForPhoto action model then
                "Venter på bildet …"

            else
                label action idle
    in
    if status model == "published" then
        [ Ui.quietButton [ disabled Unpublish ] (Run Unpublish) (label Unpublish "Gjør om til kladd")
        , Ui.primaryButton [ disabled SaveLive ] (Run SaveLive) (mainLabel SaveLive "Lagre endringene")
        ]

    else
        [ Ui.secondaryButton [ disabled SaveDraft ] (Run SaveDraft) (label SaveDraft "Lagre kladd")
        , Ui.primaryButton [ disabled Publish ] (Run Publish) (mainLabel Publish "Publiser")
        ]


messages : Model -> List (Html Msg)
messages model =
    [ if model.deleted then
        div [ A.id "slettet", A.tabindex -1 ]
            [ Ui.notice "error"
                [ p [ attribute "role" "alert", class "font-bold" ] [ text Text.eventDeleted ]
                , div [] [ Ui.primaryButton [] LeaveDeleted "Tilbake til arrangementene" ]
                ]
            ]

      else
        text ""
    , if model.statusChanged then
        Ui.notice "error" [ p [ attribute "role" "alert", class "font-bold" ] [ text (Text.statusChanged (status model)) ] ]

      else
        text ""
    , case model.result of
        Just action ->
            Ui.notice "ok"
                [ p [ class "font-bold" ] [ text (doneText action model) ]
                , case ( action, model.event ) of
                    ( Publish, Just e ) ->
                        a [ A.href e.url, A.target "_blank", A.rel "noopener", class "underline font-bold min-h-11 inline-flex items-center" ] [ text "Se siden på nettsiden (åpnes i ny fane)" ]

                    _ ->
                        text ""
                ]

        Nothing ->
            text ""
    , case model.failure of
        Just ( action, e ) ->
            div [ A.id "lagre-feil", A.tabindex -1 ]
                [ Ui.notice "error"
                    [ p [ attribute "role" "alert" ] [ text (Text.error e) ]
                    , div [] [ Ui.primaryButton [ A.disabled (held action model) ] (Run action) "Prøv igjen" ]
                    ]
                ]

        Nothing ->
            text ""
    , if List.isEmpty model.problems then
        text ""

      else
        Ui.errorList "feil-oppsummering"
            (if model.problemsFor == Publish then
                "Dette mangler før arrangementet kan publiseres:"

             else
                "Dette må rettes før det kan lagres:"
            )
            (List.map (\pr -> ( Text.problem pr, Form.fieldId pr |> Maybe.map FocusField )) model.problems)
    , if photosPending model && model.result == Nothing then
        Ui.help [] "Noen bilder klargjøres fortsatt. Du kan likevel lagre og publisere; bildene kommer på plass av seg selv."

      else
        text ""
    ]


errs : Model -> String -> List String
errs model id =
    Form.errorsFor id model.problems


text_ : Model -> String -> String -> Field -> String -> String -> Html Msg
text_ model id lbl fld value helpText =
    Ui.field
        { id = id
        , label = lbl
        , help = helpText
        , errors = errs model id
        , control = Ui.input [ A.value value, onInput (Set fld) ]
        }


formView : String -> Model -> List (Html Msg)
formView siteUrl model =
    let
        f =
            model.form

        frozen =
            model.event |> Maybe.map .slugFrozen |> Maybe.withDefault False

        year =
            String.left 4 f.start
    in
    [ Ui.card []
        [ text_ model "tittel" "Tittel" Title f.title ""
        , if frozen then
            div [ class "flex flex-col gap-1" ]
                [ p [ class "font-bold text-lg" ] [ text "Adresse til siden" ]
                , p [ class "break-all" ] [ text (model.event |> Maybe.map (.url >> Text.withoutScheme) |> Maybe.withDefault "") ]
                , Ui.help [] "Adressen endres ikke etter at siden er publisert, så lenker som er delt fortsatt virker."
                ]

          else
            Ui.field
                { id = "adresse"
                , label = "Adresse til siden (valgfritt)"
                , help =
                    Text.address
                        { site = siteUrl
                        , year = year
                        , slug = f.slug
                        , made =
                            model.event
                                |> Maybe.andThen
                                    (\e ->
                                        if e.slugFromTitle then
                                            Just e.slug

                                        else
                                            Nothing
                                    )
                        , title = f.title
                        , titleSaved = f.title == model.saved.title
                        }
                , errors = errs model "adresse"
                , control = Ui.input [ A.value f.slug, onInput (Set Slug), A.placeholder "Lages av tittelen", attribute "autocapitalize" "off", attribute "spellcheck" "false" ]
                }
        ]
    , Ui.card []
        [ Html.h2 [ class "font-display text-tre text-2xl" ] [ text "Når er det?" ]
        , div [ class "grid gap-4 sm:grid-cols-2" ]
            [ dateField model "dato" "Dato" Start f.start
            , timeField model "klokken" "Starter klokken (valgfritt)" StartTime f.startTime
            , dateField model "siste-dag" "Siste dag (valgfritt)" End f.end
            , timeField model "slutter" "Slutter klokken (valgfritt)" EndTime f.endTime
            ]
        , Ui.help [] "«Siste dag» er for arrangementer som varer flere dager på rad, som julemarkedet."
        , Ui.help [] "Klokkeslettene gjelder hver dag. Står det 12.00 og 16.00, er det åpent fra 12 til 16 alle dagene."
        , div [ A.id "flere-datoer", A.tabindex -1, class "flex flex-col gap-3" ]
            [ if List.isEmpty f.extraDates then
                text ""

              else
                p [ class "font-bold text-lg" ] [ text "Flere datoer" ]
            , ul [ class "flex flex-col gap-3" ]
                (List.indexedMap
                    (\i d ->
                        li [ class "flex flex-wrap gap-3 items-end" ]
                            [ div [ class "flex-1 min-w-48" ]
                                [ Ui.field
                                    { id = "ekstra-dato-" ++ String.fromInt i
                                    , label = "Dag " ++ String.fromInt (i + 2)
                                    , help = ""
                                    , errors = []
                                    , control = Ui.input [ A.type_ "date", A.value d, onInput (SetDate i) ]
                                    }
                                ]
                            , Ui.quietButton [ attribute "aria-label" ("Ta bort dag " ++ String.fromInt (i + 2)) ] (RemoveDate i) "Ta bort"
                            ]
                    )
                    f.extraDates
                )
            , Ui.errorText "flere-datoer-feil" (errs model "flere-datoer")
            , div []
                [ button_ [ A.id "legg-til-dato", class "inline-flex items-center min-h-11 px-4 rounded-lg border-2 border-dashed border-brown-text font-bold hover:bg-brown/20 focus-visible:outline-3 focus-visible:outline-offset-2 focus-visible:outline-sort" ]
                    AddDate
                    "+ Legg til en dag til (for kurs over flere dager)"
                ]
            , if List.isEmpty f.extraDates then
                text ""

              else
                Ui.help [] "Hver dag får samme klokkeslett som første dag."
            ]
        ]
    , mainPhotoView model
    , Ui.card []
        [ Ui.field
            { id = "kort-tekst"
            , label = "Kort tekst"
            , help = "Én eller to setninger. Vises i listen, på Google og når noen deler lenken på Facebook."
            , errors = errs model "kort-tekst"
            , control = Ui.textarea [ A.value f.summary, onInput (Set Summary), A.rows 3 ]
            }
        , p
            [ class "text-right"
            , class
                (if String.length f.summary > Form.summaryLimit then
                    "text-rust font-bold"

                 else
                    "text-sort/70"
                )
            ]
            [ text
                (String.fromInt (String.length f.summary)
                    ++ " av "
                    ++ String.fromInt Form.summaryLimit
                    ++ " tegn"
                    ++ (if String.length f.summary > Form.summaryLimit then
                            " – Google viser bare starten"

                        else
                            ""
                       )
                )
            ]
        ]
    , bodyView model
    , Ui.card []
        [ Html.h2 [ class "font-display text-tre text-2xl" ] [ text "Pris og påmelding (valgfritt)" ]
        , div [ class "grid gap-4 sm:grid-cols-2" ]
            [ Ui.field
                { id = "pris"
                , label = "Pris"
                , help = "For eksempel «250,- per person»."
                , errors = errs model "pris"
                , control = Ui.input [ A.value f.priceText, onInput (Set PriceText) ]
                }
            , Ui.field
                { id = "billettlenke"
                , label = "Lenke til billetter"
                , help = "Lim inn hele adressen, med https://."
                , errors = errs model "billettlenke"
                , control = Ui.input [ A.value f.ticketUrl, onInput (Set TicketUrl), A.type_ "url", attribute "inputmode" "url" ]
                }
            ]
        ]
    , posterView model
    , extraPhotosView model
    , Ui.card []
        [ Ui.checkbox
            { id = "avlyst"
            , label = "Arrangementet er avlyst"
            , help = "Siden blir liggende med beskjed om at det er avlyst, så lenker som er delt fortsatt virker. Lenken til billetter tas bort, og i listen står det «Avlyst»."
            , checked = f.cancelled
            , onCheck = SetCancelled
            }
        ]
    , Ui.card []
        [ Ui.checkbox
            { id = "meny"
            , label = "Vis i menyen øverst på nettsiden"
            , help = "Brukes for julemarkedet. Arrangementet får sin egen lenke i menyen til det er over."
            , checked = f.showInMenu
            , onCheck = SetMenu
            }
        , if f.showInMenu then
            Ui.field
                { id = "menynavn"
                , label = "Navn i menyen (valgfritt)"
                , help = "Kort, for eksempel «Julemarked». Står det tomt, brukes tittelen."
                , errors = errs model "menynavn"
                , control = Ui.input [ A.value f.menuLabel, onInput (Set MenuLabel) ]
                }

          else
            text ""
        ]
    ]


button_ : List (Html.Attribute Msg) -> Msg -> String -> Html Msg
button_ attrs msg s =
    Html.button (A.type_ "button" :: onClick msg :: attrs) [ text s ]


dateField : Model -> String -> String -> Field -> String -> Html Msg
dateField model id lbl fld value =
    Ui.field
        { id = id, label = lbl, help = "", errors = errs model id, control = Ui.input [ A.type_ "date", A.value value, onInput (Set fld) ] }


timeField : Model -> String -> String -> Field -> String -> Html Msg
timeField model id lbl fld value =
    Ui.field
        { id = id, label = lbl, help = "", errors = errs model id, control = Ui.input [ A.type_ "time", A.value value, onInput (Set fld) ] }


bodyView : Model -> Html Msg
bodyView model =
    let
        tool name content attrs =
            node name
                (class "inline-flex items-center justify-center min-h-11 px-4 rounded-md border border-brown-text bg-brown/20 cursor-pointer select-none hover:bg-brown/40 focus-visible:outline-3 focus-visible:outline-offset-2 focus-visible:outline-sort" :: attrs)
                [ text content ]
    in
    Ui.card []
        [ label [ A.for "hele-teksten", class "font-bold text-lg" ] [ text "Hele teksten" ]
        , Ui.help [ A.id "hele-teksten-hjelp" ] "Marker tekst og trykk på en knapp for å gjøre den fet, lage overskrift eller liste. Forhåndsvisningen viser hvordan det blir."
        , node "markdown-toolbar"
            [ attribute "for" "hele-teksten", class "flex flex-wrap gap-2", attribute "aria-label" "Formatering" ]
            [ tool "md-bold" "Fet" [ class "font-bold" ]
            , tool "md-italic" "Kursiv" [ class "italic" ]
            , tool "md-header" "Overskrift" []
            , tool "md-unordered-list" "Liste" []
            , tool "md-link" "Lenke" []
            , tool "asp-md-insert" "Telefonlenke" [ attribute "text" Venue.phoneLink ]
            ]

        -- The DOM owns the text so toolbar edits and undo work; Elm seeds it
        -- through defaultValue and listens. A new key replaces the textarea.
        , Keyed.node "div"
            []
            [ ( String.fromInt model.bodyKey
              , Ui.textarea
                    [ A.id "hele-teksten"
                    , A.rows 12
                    , A.property "defaultValue" (E.string model.form.body)
                    , onInput (Set Body)
                    , attribute "aria-describedby" "hele-teksten-hjelp"
                    ]
                    []
              )
            ]
        , Ui.errorText "hele-teksten-feil" (errs model "hele-teksten")
        ]


mainPhotoView : Model -> Html Msg
mainPhotoView model =
    Ui.card [ A.id "bilde" ]
        [ Html.h2 [ class "font-display text-tre text-2xl" ] [ text "Bilde" ]
        , Ui.help [] "Vises i listen over arrangementer, øverst på siden og når noen deler lenken."
        , case model.form.mainPhoto |> Maybe.andThen (\r -> Photos.get r.id model.photos |> Maybe.map (Tuple.pair r)) of
            Just ( ref, photo ) ->
                div [ class "flex flex-wrap gap-5 items-start" ]
                    [ Photos.image [ class "w-36 h-44 rounded-lg" ] photo
                    , div [ class "flex-1 min-w-60 flex flex-col gap-4" ]
                        [ Photos.statusView PhotosMsg photo
                        , div [ class "flex flex-wrap gap-2" ]
                            [ Ui.secondaryButton [ A.id "hovedbilde" ] (PhotosMsg (Photos.pick Photos.Main False)) "Bytt bilde"
                            , if List.isEmpty (usableKinds photo) then
                                -- Too small for every crop; the notes below say what is shown instead.
                                text ""

                              else
                                -- Not while a new photo is on its way: the dialog would crop
                                -- the one it replaces.
                                Ui.secondaryButton [ A.id "beskjaer", A.disabled (not photo.status.previewReady || Photos.arriving Photos.Main model.photos) ] OpenCrop "Beskjær"
                            , Ui.quietButton [] RemoveMain "Ta bort bildet"
                            ]
                        , if Photos.isPending photo && not photo.status.previewReady then
                            Ui.help [] "Du kan beskjære bildet så snart det vises."

                          else
                            text ""
                        , smallPhotoNote photo
                        , altField model ref
                        , Photos.photographerField { photoId = ref.id, selected = ref.photographerId, onSelect = SetPhotographer ref.id, toMsg = PhotosMsg } model.photos
                        ]
                    ]

            Nothing ->
                div [ class "flex flex-col gap-2" ]
                    [ div [] [ Ui.primaryButton [ A.id "hovedbilde", attribute "aria-describedby" "hovedbilde-feil" ] (PhotosMsg (Photos.pick Photos.Main False)) "Velg bilde" ]
                    , Ui.errorText "hovedbilde-feil" (errs model "hovedbilde")
                    ]
        , Ui.errorText "hovedbilde-feil2"
            (if model.form.mainPhoto == Nothing then
                []

             else
                errs model "hovedbilde"
            )
        , div [ class "flex flex-col gap-2" ] (List.map (Photos.uploadRow PhotosMsg) (Photos.uploadsFor Photos.Main model.photos))
        ]


{-| How the main photo fares in each crop: what a kind it is too small for
gets instead, and which kinds will look soft, said once beside the photo.
The crop dialog says it again where she would look for it.
-}
smallPhotoNote : Photo -> Html Msg
smallPhotoNote photo =
    let
        size =
            { width = photo.width, height = photo.height }

        note kind =
            case ( Crop.usable kind size, kind.quality.soft ) of
                ( False, False ) ->
                    Just ( False, fallbackText kind )

                ( False, True ) ->
                    Just ( True, fallbackText kind ++ " " ++ Text.softCentred )

                ( True, True ) ->
                    Just ( True, Text.softKind kind.usedFor )

                ( True, False ) ->
                    Nothing

        notes =
            List.filterMap note (Crop.kinds photo.quality)

        soft =
            List.filter Tuple.first notes |> List.map Tuple.second

        calm =
            List.filter (not << Tuple.first) notes |> List.map Tuple.second
    in
    if List.isEmpty notes then
        text ""

    else
        div [ class "flex flex-col gap-2" ]
            (List.map (Ui.help []) calm
                ++ (if List.isEmpty soft then
                        []

                    else
                        [ Ui.verdict "soft" [ A.id "bilde-uskarpt" ] (soft ++ [ Text.askForOriginal ]) ]
                   )
            )


{-| The crops the photo is large enough for; the dialog opens on the first.
-}
usableKinds : Photo -> List Crop.Kind
usableKinds photo =
    List.filter (\k -> Crop.usable k { width = photo.width, height = photo.height }) (Crop.kinds photo.quality)


fallbackText : Crop.Kind -> String
fallbackText kind =
    Text.noCrop kind.key kind.quality.minWidth


altField : Model -> PhotoRef -> Html Msg
altField model ref =
    let
        id =
            "alt-" ++ String.fromInt ref.id
    in
    Ui.field
        { id = id
        , label = "Beskriv bildet"
        , help = "Hva viser bildet? Leses opp for blinde, og hjelper Google å forstå bildet."
        , errors = errs model id
        , control = Ui.input [ A.value ref.alt, onInput (SetAlt ref.id) ]
        }


captionField : PhotoRef -> Html Msg
captionField ref =
    Ui.field
        { id = "bildetekst-" ++ String.fromInt ref.id
        , label = Text.captionLabel
        , help = Text.captionHelp
        , errors = []
        , control = Ui.input [ A.value ref.caption, onInput (SetCaption ref.id) ]
        }


posterView : Model -> Html Msg
posterView model =
    Ui.card [ A.id "plakat-seksjon" ]
        [ Html.h2 [ class "font-display text-tre text-2xl" ] [ text "Plakat (valgfritt)" ]
        , Ui.help [] "Last opp plakaten til arrangementet her. Hele plakaten vises på arrangementets side, og den blir bildet folk ser når lenken deles på Facebook."
        , case model.form.poster |> Maybe.andThen (\r -> Photos.get r.id model.photos |> Maybe.map (Tuple.pair r)) of
            Just ( ref, photo ) ->
                let
                    id =
                        "alt-" ++ String.fromInt ref.id
                in
                div [ class "flex flex-wrap gap-5 items-start" ]
                    [ Photos.image [ class "w-36 h-44 rounded-lg" ] photo
                    , div [ class "flex-1 min-w-60 flex flex-col gap-4" ]
                        [ Photos.statusView PhotosMsg photo
                        , div [ class "flex flex-wrap gap-2" ]
                            [ Ui.secondaryButton [ A.id "plakat" ] (PhotosMsg (Photos.pick Photos.Poster False)) "Bytt plakat"
                            , Ui.quietButton [] RemovePoster "Ta bort plakaten"
                            ]
                        , if photo.quality.full.soft then
                            Ui.verdict "info" [] [ Text.smallPoster ]

                          else
                            text ""
                        , Ui.field
                            { id = id
                            , label = "Hva står på plakaten?"
                            , help = "Skriv det viktigste som står på plakaten, som hva, når og hvor. Teksten leses opp for blinde og hjelper Google."
                            , errors = errs model id
                            , control = Ui.input [ A.value ref.alt, onInput (SetAlt ref.id) ]
                            }
                        ]
                    ]

            Nothing ->
                div [] [ Ui.secondaryButton [ A.id "plakat", attribute "aria-describedby" "plakat-feil" ] (PhotosMsg (Photos.pick Photos.Poster False)) "Velg plakat" ]
        , Ui.errorText "plakat-feil" (errs model "plakat")
        , div [ class "flex flex-col gap-2" ] (List.map (Photos.uploadRow PhotosMsg) (Photos.uploadsFor Photos.Poster model.photos))
        ]


extraPhotosView : Model -> Html Msg
extraPhotosView model =
    let
        n =
            List.length model.form.extraPhotos
    in
    Ui.card [ A.id "flere-bilder-seksjon" ]
        [ Html.h2 [ class "font-display text-tre text-2xl" ] [ text "Flere bilder (valgfritt)" ]
        , Ui.help [] "Vises nederst på siden til arrangementet, i rekkefølgen under."
        , ul [ class "flex flex-col gap-4" ]
            (List.indexedMap
                (\i ref ->
                    case Photos.get ref.id model.photos of
                        Just photo ->
                            li [ class "flex flex-wrap gap-4 items-start border-t border-brown pt-4 first:border-0 first:pt-0" ]
                                [ Photos.image [ class "w-28 h-28 rounded-lg" ] photo
                                , div [ class "flex-1 min-w-60 flex flex-col gap-3" ]
                                    [ p [ class "font-bold" ] [ text ("Bilde " ++ String.fromInt (i + 1) ++ " av " ++ String.fromInt n) ]
                                    , Photos.statusView PhotosMsg photo
                                    , Photos.sizeNote photo
                                    , altField model ref
                                    , captionField ref
                                    , Photos.photographerField { photoId = ref.id, selected = ref.photographerId, onSelect = SetPhotographer ref.id, toMsg = PhotosMsg } model.photos
                                    , div [ class "flex flex-wrap gap-2" ]
                                        [ Ui.secondaryButton [ A.id (Ui.moveId i -1), A.disabled (i == 0), attribute "aria-label" ("Flytt bilde " ++ String.fromInt (i + 1) ++ " tidligere") ] (MoveExtra i -1) "↑ Tidligere"
                                        , Ui.secondaryButton [ A.id (Ui.moveId i 1), A.disabled (i == n - 1), attribute "aria-label" ("Flytt bilde " ++ String.fromInt (i + 1) ++ " senere") ] (MoveExtra i 1) "↓ Senere"
                                        , Ui.quietButton [ attribute "aria-label" ("Ta bort bilde " ++ String.fromInt (i + 1)) ] (RemoveExtra i) "Ta bort"
                                        ]
                                    ]
                                ]

                        Nothing ->
                            text ""
                )
                model.form.extraPhotos
            )
        , div [ class "flex flex-col gap-2" ] (List.map (Photos.uploadRow PhotosMsg) (Photos.uploadsFor Photos.Extra model.photos))
        , Ui.errorText "flere-bilder-feil" (errs model "flere-bilder")
        , div [] [ Ui.secondaryButton [ A.id "flere-bilder" ] (PhotosMsg (Photos.pick Photos.Extra True)) "+ Legg til bilder" ]
        ]



-- PREVIEW


previewView : Model -> Html Msg
previewView model =
    let
        pv =
            model.preview

        toggle current value lbl msg =
            Html.button
                [ A.type_ "button"
                , onClick (msg value)
                , attribute "aria-pressed"
                    (if current == value then
                        "true"

                     else
                        "false"
                    )
                , class "min-h-11 px-4 font-bold focus-visible:outline-3 focus-visible:-outline-offset-4 focus-visible:outline-mose aria-pressed:bg-sort aria-pressed:text-white bg-white text-sort"
                ]
                [ text lbl ]

        ( w, h ) =
            if pv.device == "mobil" then
                ( 390, 740 )

            else
                ( 1280, 800 )
    in
    Html.section
        [ A.id "forhandsvisning"
        , attribute "aria-labelledby" "forhandsvisning-tittel"
        , class "bg-white border border-brown rounded-xl p-4 md:p-5 flex flex-col gap-4 lg:sticky lg:top-24"
        ]
        [ Html.h2 [ A.id "forhandsvisning-tittel", class "font-display text-tre text-3xl" ] [ text "Slik ser det ut" ]
        , div [ class "flex flex-wrap gap-3" ]
            [ div [ class "inline-flex border-2 border-sort rounded-lg overflow-hidden", attribute "role" "group", attribute "aria-label" "Skjerm" ]
                [ toggle pv.device "mobil" "Mobil" SetDevice, toggle pv.device "pc" "PC" SetDevice ]
            , div [ class "inline-flex border-2 border-sort rounded-lg overflow-hidden", attribute "role" "group", attribute "aria-label" "Side" ]
                [ toggle pv.view "page" "Egen side" SetView, toggle pv.view "list" "I listen" SetView ]
            ]
        , if pv.failed then
            Ui.notice "error"
                [ p [] [ text "Klarte ikke å lage forhåndsvisningen. Det du har skrevet er ikke borte." ]
                , div [] [ Ui.secondaryButton [] RetryPreview "Prøv igjen" ]
                ]

          else if pv.waiting then
            Ui.spinnerText "Oppdaterer …"

          else
            Ui.help [] "Oppdateres mens du skriver."
        , case pv.html of
            Just html ->
                node "asp-fit"
                    [ attribute "width" (String.fromInt w)
                    , attribute "height" (String.fromInt h)
                    , class "block w-full overflow-hidden bg-white"
                    , class
                        (if pv.device == "mobil" then
                            "mx-auto max-w-[406px] border-8 border-sort rounded-[2rem]"

                         else
                            "border-4 border-sort rounded-lg"
                        )
                    ]
                    [ iframe
                        [ A.srcdoc html
                        , attribute "sandbox" "allow-same-origin"
                        , A.title
                            ("Forhåndsvisning på "
                                ++ (if pv.device == "mobil" then
                                        "mobil"

                                    else
                                        "PC"
                                   )
                            )
                        , style "width" (String.fromInt w ++ "px")
                        , style "height" (String.fromInt h ++ "px")
                        , style "transform" "scale(var(--asp-scale, 1))"
                        , style "transform-origin" "0 0"
                        , class "block border-0"
                        ]
                        []
                    ]

            Nothing ->
                div [ class "h-64 rounded-lg bg-kalk/30" ] []
        ]



-- DIALOGS


cropDialog : Model -> Html Msg
cropDialog model =
    case ( model.crop, model.crop |> Maybe.andThen (\c -> Photos.get c.photoId model.photos) ) of
        ( Just c, Just photo ) ->
            let
                size =
                    { width = photo.width, height = photo.height }

                current =
                    Crop.find photo.quality c.kind

                -- Polite, and only its words change, so a screen reader
                -- hears it as the frame crosses a limit, not on every move.
                sharpnessLine =
                    case Dict.get c.kind c.rects of
                        Just r ->
                            let
                                floorLine =
                                    if Crop.atFloor current r then
                                        [ Text.atFloor ]

                                    else
                                        []

                                ( kind, lines ) =
                                    case Crop.sharpness current (Dict.get c.kind photo.crops) r of
                                        Crop.Sharp ->
                                            ( "sharp", Text.sharp :: floorLine )

                                        Crop.Soft ->
                                            ( "soft", Text.softCrop :: floorLine ++ [ Text.askForOriginal ] )

                                        Crop.TooSmall ->
                                            ( "error", [ Text.cropTooSmall ] )
                            in
                            Ui.verdict kind [] lines

                        Nothing ->
                            text ""

                cropErrors =
                    case c.error of
                        Just (Api.Problems ps) ->
                            List.map Text.problem ps

                        Just e ->
                            [ Text.error e ]

                        Nothing ->
                            []

                navButton lbl aria msg =
                    Html.button
                        [ A.type_ "button"
                        , onClick msg
                        , A.disabled c.saving
                        , attribute "aria-label" aria
                        , class "min-w-12 min-h-12 rounded-lg border-2 border-sort bg-white font-bold text-xl hover:bg-brown/20 focus-visible:outline-3 focus-visible:outline-offset-2 focus-visible:outline-sort"
                        ]
                        [ text lbl ]
            in
            Ui.modal { id = "beskjaer-dialog", title = "Beskjær bildet", onClose = CloseCrop, wide = True }
                [ Ui.help [] "Flytt og dra i rammen, eller bruk knappene. Det som er innenfor rammen, vises på nettsiden. Trykk på et av de små bildene for å velge hvilket utsnitt du endrer."
                , div [ class "flex flex-wrap gap-6 items-start" ]
                    [ div [ class "flex-[2_1_22rem] min-w-0 flex flex-col gap-4" ]
                        [ p [ class "font-bold text-lg" ] [ text (current.name ++ ": " ++ current.usedFor) ]
                        , Keyed.node "div"
                            [ class "bg-sort rounded-lg overflow-hidden", A.property "inert" (E.bool c.saving) ]
                            [ ( String.fromInt c.photoId ++ "/" ++ c.kind
                              , node "asp-cropper"
                                    [ attribute "src" photo.previewUrl
                                    , attribute "source-width" (String.fromInt photo.width)
                                    , attribute "source-height" (String.fromInt photo.height)
                                    , attribute "aspect" (Crop.aspectString current)
                                    , attribute "rect" (Dict.get c.kind c.rects |> Maybe.map Crop.rectString |> Maybe.withDefault "")
                                    , on "crop" (D.field "detail" Api.rectDecoder |> D.map (GotCrop c.kind))
                                    ]
                                    []
                              )
                            ]
                        , div [ class "flex flex-wrap gap-2 items-center", attribute "role" "group", attribute "aria-label" "Flytt eller endre rammen" ]
                            [ navButton "←" "Flytt rammen til venstre" (CropNudge -1 0)
                            , navButton "→" "Flytt rammen til høyre" (CropNudge 1 0)
                            , navButton "↑" "Flytt rammen opp" (CropNudge 0 -1)
                            , navButton "↓" "Flytt rammen ned" (CropNudge 0 1)
                            , Ui.secondaryButton [ A.disabled c.saving ] (CropResize 1.1) "Større"
                            , Ui.secondaryButton [ A.disabled c.saving ] (CropResize (1 / 1.1)) "Mindre"
                            ]
                        ]
                    , div [ class "flex-[1_1_14rem] flex flex-col gap-4", attribute "role" "group", attribute "aria-label" "Utsnitt" ]
                        (List.map (cropChoice photo c) (Crop.kinds photo.quality))
                    ]
                , Ui.errorText "beskjaer-feil" cropErrors
                , Ui.help [] "Beskjæringen gjelder med en gang du trykker «Bruk», også hvis arrangementet allerede er publisert."
                , div [ class "sticky bottom-0 -mx-4 md:-mx-8 -mb-4 md:-mb-8 px-4 md:px-8 py-4 bg-white flex flex-wrap gap-3 justify-end items-center border-t border-brown" ]
                    -- In the sticky footer, beside Bruk: in sight on any
                    -- screen, and its changing length never moves the frame
                    -- she is dragging.
                    [ div [ A.id "beskjaer-skarphet", attribute "aria-live" "polite", attribute "role" "status", class "flex-[1_1_18rem] min-w-0" ] [ sharpnessLine ]
                    , Ui.secondaryButton [ A.disabled c.saving ] CloseCrop "Avbryt"
                    , Ui.primaryButton [ A.disabled c.saving, A.autofocus True ]
                        SaveCrop
                        (if c.saving then
                            "Lagrer …"

                         else
                            "Bruk"
                        )
                    ]
                ]

        _ ->
            text ""


cropChoice : Photo -> CropDialog -> Crop.Kind -> Html Msg
cropChoice photo c kind =
    let
        boxWidth =
            if kind.key == "card" then
                112

            else
                208

        r =
            Dict.get kind.key c.rects |> Maybe.withDefault { x = 0, y = 0, w = photo.width, h = photo.height }

        t =
            Crop.thumb { width = photo.width, height = photo.height } boxWidth r

        px v =
            String.fromFloat v ++ "px"

        picture =
            div [ class "relative overflow-hidden rounded bg-kalk/40 shrink-0", style "width" (px boxWidth), style "height" (px t.boxHeight) ]
                [ img
                    [ A.src photo.previewUrl
                    , A.alt ""
                    , class "absolute max-w-none"
                    , style "width" (px t.imgWidth)
                    , style "height" (px t.imgHeight)
                    , style "left" (px t.left)
                    , style "top" (px t.top)
                    ]
                    []
                ]
    in
    if Crop.usable kind { width = photo.width, height = photo.height } then
        Html.button
            [ A.type_ "button"
            , onClick (CropKind kind.key)
            , attribute "aria-pressed"
                (if c.kind == kind.key then
                    "true"

                 else
                    "false"
                )
            , class "flex flex-col gap-2 items-start text-left p-2 rounded-lg border-2 border-transparent aria-pressed:border-sort aria-pressed:bg-brown/20 hover:bg-brown/10 focus-visible:outline-3 focus-visible:outline-offset-2 focus-visible:outline-sort"
            ]
            [ picture
            , span [ class "font-bold" ]
                [ text
                    (kind.usedFor
                        ++ (if c.kind == kind.key then
                                " (endres nå)"

                            else
                                ""
                           )
                    )
                ]
            ]

    else
        div [ class "flex flex-col gap-2 items-start p-2", attribute "data-crop-unusable" kind.key ]
            [ span [ class "font-bold" ] [ text kind.usedFor ]
            , if kind.quality.soft then
                Ui.verdict "soft" [] [ fallbackText kind ++ " " ++ Text.softCentred, Text.askForOriginal ]

              else
                Ui.help [] (fallbackText kind)
            ]


conflictDialog : Model -> Html Msg
conflictDialog model =
    case model.conflict of
        Just c ->
            let
                -- Either answer may send her form, so both wait as a save does.
                buttons theirsLabel mineLabel =
                    div [ class "flex flex-col sm:flex-row gap-3 justify-end" ]
                        [ Ui.secondaryButton [ A.disabled (held c.action model) ] TakeTheirs theirsLabel
                        , Ui.primaryButton [ A.autofocus True, A.disabled (held c.action model) ]
                            KeepMine
                            (if held c.action model then
                                "Venter på bildet …"

                             else
                                mineLabel
                            )
                        ]
            in
            if not (List.isEmpty c.photos) then
                Ui.modal { id = "konflikt-dialog", title = Text.photoConflictTitle, onClose = CloseConflict, wide = False }
                    [ p [ class "text-lg" ] [ text (Text.photoConflict (List.map .alt c.photos)) ]
                    , p [ class "text-lg" ] [ text (Text.photoConflictChoice (eventChangedToo c model)) ]
                    , buttons "Bruk deres" "Bruk min"
                    ]

            else
                Ui.modal { id = "konflikt-dialog", title = "Noen andre har endret arrangementet", onClose = CloseConflict, wide = False }
                    [ p [ class "text-lg" ] [ text "Mens du skrev, har noen andre lagret endringer i dette arrangementet. Det du har skrevet er ikke lagret ennå, men det er ikke borte." ]
                    , p [ class "text-lg" ] [ text "Vil du lagre din versjon over deres, eller hente deres versjon og la din være?" ]
                    , buttons "Hent deres versjon" "Lagre min versjon"
                    ]

        Nothing ->
            text ""


{-| There is no way past it but an answer: typing on would write over the
copy it offers.
-}
offerDialog : Model -> Html Msg
offerDialog model =
    case model.offer of
        Just o ->
            Ui.modal { id = "hent-frem-dialog", title = "Vil du hente frem det du skrev?", onClose = Ignored, wide = False }
                [ p [ class "text-lg" ] [ text "Sist du skrev her, ble siden lukket før alt var lagret. Det du skrev, er tatt vare på." ]
                , p [ class "text-lg" ] [ text "Henter du det frem, kan du lese over det og lagre når du er klar. Ingenting endres på nettsiden før du lagrer." ]
                , case o.error of
                    Just e ->
                        Ui.notice "error" [ p [ attribute "role" "alert" ] [ text (Text.error e) ] ]

                    Nothing ->
                        text ""
                , div [ class "flex flex-col sm:flex-row gap-3 justify-end" ]
                    [ Ui.dangerButton [] ThrowAway "Kast det"
                    , Ui.primaryButton [ A.autofocus True ] BringBack "Hent det frem"
                    ]
                ]

        Nothing ->
            text ""
