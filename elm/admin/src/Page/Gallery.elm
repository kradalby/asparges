module Page.Gallery exposing (Model, Msg(..), OrderSave(..), Save(..), creditOf, init, isDirty, merge, photoInput, subscriptions, update, view)

{-| "Galleri": the photos on /galleri, in order. Every change is saved at
once (there is no save button to forget); what could not be saved says so
next to the photo, with a way to try again.
-}

import Api exposing (Photo, UsedBy)
import Dict exposing (Dict)
import Form
import Html exposing (Html, div, li, p, span, text, ul)
import Html.Attributes as A exposing (attribute, class)
import Html.Events exposing (on, onInput, targetValue)
import Json.Decode as D
import Photos
import Text
import Ui


type alias Model =
    { loading : Loading

    -- The order she sees, and the last one read from or confirmed by the
    -- server, which merges start from.
    , order : List Int
    , savedOrder : List Int
    , orderSave : OrderSave
    , orderFailed : Maybe Api.Error

    -- What she changed on a photo that the server has not confirmed yet.
    , alts : Dict Int String
    , captions : Dict Int String
    , credits : Dict Int (Maybe Int)

    -- The version of the photo each of those changes was made from; it goes
    -- with the save, so a change made elsewhere meanwhile is a conflict, not
    -- written over. A read never moves it, only a save the server took or
    -- «Bruk min».
    , bases : Dict Int Int
    , saves : Dict Int Save
    , photos : Photos.Model
    , delete : Maybe Delete
    , announce : String
    }


{-| One order save at a time, each reading the gallery first and naming
what it read: a later order then never loses to an earlier answer, and
photos someone else added meanwhile are kept instead of being dropped (and
deleted a week later). One added between the read and the write makes the
write a conflict, and it starts again from a new read.
-}
type OrderSave
    = Idle
    | Reading
    | Writing


type Loading
    = Loading
    | LoadFailed Api.Error
    | Ready


{-| One save per photo at a time, each naming the version the last one
made. Saving True: she changed the photo again while it was out.
-}
type Save
    = Saving Bool
    | Saved
    | SaveFailed Api.Error


type alias Delete =
    { id : Int, state : DeleteState }


type DeleteState
    = Asking
    | Deleting
    | InUse (List UsedBy)
    | DeleteFailed Api.Error


init : ( Model, Cmd Msg )
init =
    let
        ( photos, cmd ) =
            Photos.init
    in
    ( { loading = Loading
      , order = []
      , savedOrder = []
      , orderSave = Idle
      , orderFailed = Nothing
      , alts = Dict.empty
      , captions = Dict.empty
      , credits = Dict.empty
      , bases = Dict.empty
      , saves = Dict.empty
      , photos = photos
      , delete = Nothing
      , announce = ""
      }
    , Cmd.batch [ Api.getGallery Loaded, Cmd.map PhotosMsg cmd ]
    )


isDirty : Model -> Bool
isDirty model =
    model.order
        /= model.savedOrder
        || model.orderSave
        /= Idle
        || Photos.unsaved model.photos
        -- A save still out may meet a conflict, or be followed by what she
        -- typed meanwhile; leaving would lose either.
        || List.any (\s -> s == Saving False || s == Saving True) (Dict.values model.saves)
        || List.any (\( id, alt ) -> Just (String.trim alt) /= Maybe.map .alt (Photos.get id model.photos)) (Dict.toList model.alts)
        || List.any (\( id, c ) -> Just (String.trim c) /= Maybe.map .caption (Photos.get id model.photos)) (Dict.toList model.captions)
        || List.any (\( id, ph ) -> Just ph /= Maybe.map storedCredit (Photos.get id model.photos)) (Dict.toList model.credits)


type Msg
    = Loaded (Result Api.Error (List Photo))
    | RetryLoad
    | PhotosMsg Photos.Msg
    | Move Int Int
    | GotCurrent (Result Api.Error (List Photo))
    | OrderSaved (Result Api.Error (List Photo))
    | RetryOrder
    | SetAlt Int String
    | SetCaption Int String
    | SavePhoto Int
    | SetPhotographer Int (Maybe Int)
    | PhotoSaved Int (Result Api.Error Photo)
    | KeepMine Int
    | TakeStored Int
    | AskDelete Int
    | ConfirmDelete
    | Deleted Int (Result Api.Error ())
    | RemoveFromGallery Int
    | CloseDelete
    | Hidden
    | Ignored


update : Msg -> Model -> ( Model, Cmd Msg )
update msg model =
    case msg of
        Loaded (Ok photos) ->
            ( { model | loading = Ready, order = List.map .id photos, savedOrder = List.map .id photos, photos = Photos.add photos model.photos }, Cmd.none )

        Loaded (Err e) ->
            ( { model | loading = LoadFailed e }, Cmd.none )

        RetryLoad ->
            ( { model | loading = Loading }, Api.getGallery Loaded )

        PhotosMsg pm ->
            let
                ( photos, cmd, outs ) =
                    Photos.update pm model.photos
            in
            List.foldl applyOut ( { model | photos = photos }, Cmd.map PhotosMsg cmd ) outs

        Move i d ->
            let
                order =
                    Form.move i d model.order
            in
            saveOrder order
                ( { model | announce = Text.movedTo (clamp 1 (List.length order) (i + d + 1)) }
                , focus (Ui.movedFocus (List.length order) (i + d) d)
                )

        GotCurrent (Ok current) ->
            let
                ids =
                    List.map .id current

                order =
                    merge { mine = model.order, known = model.savedOrder, server = ids }

                gone =
                    List.filter (\id -> not (List.member id order)) model.order

                m =
                    List.foldl forget { model | photos = List.foldl Photos.remove (Photos.add current model.photos) gone } gone
                        |> (\x ->
                                if List.any (\id -> pending id model) gone then
                                    { x | announce = Text.photoRemovedElsewhere }

                                else
                                    x
                           )
            in
            if order == ids then
                ( { m | order = order, savedOrder = ids, orderSave = Idle }, Cmd.none )

            else
                -- Her order now holds what this read showed, so the next
                -- merge starts from it: a photo added since and then taken
                -- out elsewhere must not come back as hers.
                ( { m | order = order, savedOrder = ids, orderSave = Writing }, Api.setGallery { order = order, seen = ids } OrderSaved )

        GotCurrent (Err e) ->
            ( { model | orderSave = Idle, orderFailed = Just e }, Cmd.none )

        OrderSaved (Ok photos) ->
            let
                m =
                    { model | orderSave = Idle, savedOrder = List.map .id photos, photos = Photos.add photos model.photos }
            in
            if m.order == m.savedOrder then
                ( m, Cmd.none )

            else
                -- She moved or added a photo while this one was out.
                saveOrder m.order ( m, Cmd.none )

        OrderSaved (Err (Api.Conflict _ _)) ->
            -- Someone else changed it since the read: read and merge again.
            saveOrder model.order ( { model | orderSave = Idle }, Cmd.none )

        OrderSaved (Err e) ->
            ( { model | orderSave = Idle, orderFailed = Just e }, Cmd.none )

        RetryOrder ->
            saveOrder model.order ( model, Cmd.none )

        SetAlt id s ->
            ( started id { model | alts = Dict.insert id s model.alts, saves = typed id model.saves }, Cmd.none )

        SetCaption id s ->
            ( started id { model | captions = Dict.insert id s model.captions, saves = typed id model.saves }, Cmd.none )

        SavePhoto id ->
            savePhoto id model

        SetPhotographer id ph ->
            savePhoto id (started id { model | credits = Dict.insert id ph model.credits })

        PhotoSaved id (Ok photo) ->
            { model
                | photos = Photos.add [ photo ] model.photos
                , saves = Dict.insert id Saved model.saves

                -- Keep what she changed while the save was out.
                , alts =
                    if Maybe.map String.trim (Dict.get id model.alts) == Just photo.alt then
                        Dict.remove id model.alts

                    else
                        model.alts
                , captions =
                    if Maybe.map String.trim (Dict.get id model.captions) == Just photo.caption then
                        Dict.remove id model.captions

                    else
                        model.captions
                , credits =
                    if Dict.get id model.credits == Just (storedCredit photo) then
                        Dict.remove id model.credits

                    else
                        model.credits
                , announce = "Lagret."
            }
                |> (\m ->
                        -- What she changed while it was out is made from this save.
                        { m
                            | bases =
                                if Dict.member id m.alts || Dict.member id m.captions || Dict.member id m.credits then
                                    Dict.insert id photo.version m.bases

                                else
                                    Dict.remove id m.bases
                        }
                   )
                |> (\m ->
                        if Dict.get id model.saves == Just (Saving True) then
                            savePhoto id m

                        else if pending id m then
                            -- Typed while it was out and not sent yet: that
                            -- is not saved, so the card must not say so.
                            ( { m | saves = Dict.remove id m.saves, announce = "" }, Cmd.none )

                        else
                            ( m, Cmd.none )
                   )

        PhotoSaved id (Err (Api.Conflict _ stored)) ->
            -- What she typed stays in the fields; the photo underneath is
            -- theirs, so a field she did not touch keeps their words.
            ( { model
                | photos = Photos.add stored model.photos
                , saves = Dict.insert id (SaveFailed (Api.Conflict Nothing stored)) model.saves
                , announce = "Ikke lagret. " ++ Text.photoChanged
              }
            , Cmd.none
            )

        PhotoSaved id (Err e) ->
            if Api.gone e then
                -- Deleted elsewhere: its card would offer a retry forever.
                ( drop id { model | announce = Text.photoRemovedElsewhere }, Cmd.none )

            else
                ( { model | saves = Dict.insert id (SaveFailed e) model.saves, announce = "Ikke lagret. " ++ Text.error e }, Cmd.none )

        KeepMine id ->
            case Dict.get id model.saves of
                Just (SaveFailed (Api.Conflict _ stored)) ->
                    savePhoto id { model | bases = List.foldl (\p -> Dict.insert p.id p.version) model.bases (List.filter (\p -> p.id == id) stored) }

                _ ->
                    savePhoto id model

        TakeStored id ->
            ( { model
                | alts = Dict.remove id model.alts
                , captions = Dict.remove id model.captions
                , credits = Dict.remove id model.credits
                , bases = Dict.remove id model.bases
                , saves = Dict.remove id model.saves
                , announce = Text.tookTheirs
              }
            , Cmd.none
            )

        AskDelete id ->
            ( { model | delete = Just { id = id, state = Asking } }, Cmd.none )

        ConfirmDelete ->
            case model.delete of
                Just d ->
                    ( { model | delete = Just { d | state = Deleting } }, Api.deletePhoto d.id (Deleted d.id) )

                Nothing ->
                    ( model, Cmd.none )

        Deleted id (Ok ()) ->
            ( { model | delete = Nothing } |> drop id |> (\m -> { m | announce = "Bildet er slettet." })
            , focus "legg-til-bilder"
            )

        Deleted id (Err (Api.PhotoInUse used)) ->
            ( { model | delete = Just { id = id, state = InUse used } }, Cmd.none )

        Deleted id (Err e) ->
            if Api.gone e then
                -- Deleted elsewhere first: what she asked for is done.
                update (Deleted id (Ok ())) model

            else
                ( { model | delete = Just { id = id, state = DeleteFailed e } }, Cmd.none )

        RemoveFromGallery id ->
            let
                m =
                    forget id model
            in
            saveOrder (List.filter ((/=) id) model.order)
                ( { m | delete = Nothing, announce = "Bildet er tatt ut av galleriet." }, focus "legg-til-bilder" )

        CloseDelete ->
            if Maybe.map .state model.delete == Just Deleting then
                -- Its answer closes it: closed now, she would take the
                -- delete that still lands as undone.
                ( model, Cmd.none )

            else
                ( { model | delete = Nothing }
                , model.delete |> Maybe.map (\d -> focus ("slett-" ++ String.fromInt d.id)) |> Maybe.withDefault Cmd.none
                )

        Hidden ->
            -- The tab may never come back: what is in a field is saved as
            -- when she goes on from it.
            List.filter (\id -> pending id model) model.order
                |> List.foldl (\id ( m, cmd ) -> savePhoto id m |> Tuple.mapSecond (\c -> Cmd.batch [ cmd, c ])) ( model, Cmd.none )

        Ignored ->
            ( model, Cmd.none )


{-| The order to save: hers, with what the server shows changed by someone
else since she last heard from it. A photo she never saw is kept (at the
end); one taken out elsewhere stays out; one she took out stays out. If she
only added or took out photos, the order is the server's, so another
admin's move is not undone by her addition.
-}
merge : { mine : List Int, known : List Int, server : List Int } -> List Int
merge { mine, known, server } =
    let
        added =
            List.filter (\id -> not (List.member id known)) mine

        moved =
            mine /= List.filter (\id -> List.member id mine) known ++ added
    in
    if moved then
        List.filter (\id -> List.member id server || not (List.member id known)) mine
            ++ List.filter (\id -> not (List.member id mine) && not (List.member id known)) server

    else
        List.filter (\id -> List.member id mine || not (List.member id known)) server
            ++ List.filter (\id -> not (List.member id server)) added


applyOut : Photos.Out -> ( Model, Cmd Msg ) -> ( Model, Cmd Msg )
applyOut out ( model, cmd ) =
    case out of
        Photos.Added _ p ->
            if List.member p.id model.order then
                ( model, cmd )

            else
                saveOrder (model.order ++ [ p.id ]) ( model, cmd )

        Photos.Credit id ph ->
            let
                ( m, c ) =
                    update (SetPhotographer id ph) model
            in
            ( m, Cmd.batch [ cmd, c ] )


{-| Asks for the gallery as it is now, unless a save is already out; its
answer sends the order again if she has changed it since.
-}
saveOrder : List Int -> ( Model, Cmd Msg ) -> ( Model, Cmd Msg )
saveOrder order ( model, cmd ) =
    if model.orderSave == Idle then
        ( { model | order = order, orderSave = Reading, orderFailed = Nothing }
        , Cmd.batch [ cmd, Api.getGallery GotCurrent ]
        )

    else
        ( { model | order = order, orderFailed = Nothing }, cmd )


altOf : Int -> Model -> String
altOf id model =
    case Dict.get id model.alts of
        Just s ->
            s

        Nothing ->
            Photos.get id model.photos |> Maybe.map .alt |> Maybe.withDefault ""


captionOf : Int -> Model -> String
captionOf id model =
    case Dict.get id model.captions of
        Just s ->
            s

        Nothing ->
            Photos.get id model.photos |> Maybe.map .caption |> Maybe.withDefault ""


{-| The photographer she chose for the photo, saved or not.
-}
creditOf : Int -> Model -> Maybe Int
creditOf id model =
    case Dict.get id model.credits of
        Just ph ->
            ph

        Nothing ->
            Photos.get id model.photos |> Maybe.andThen storedCredit


storedCredit : Photo -> Maybe Int
storedCredit photo =
    Maybe.map .id photo.photographer


{-| Typing hides "Lagret" and an old failure, never a save that is out.
-}
typed : Int -> Dict Int Save -> Dict Int Save
typed id =
    Dict.update id
        (Maybe.andThen
            (\s ->
                case s of
                    Saving _ ->
                        Just s

                    _ ->
                        Nothing
            )
        )


savePhoto : Int -> Model -> ( Model, Cmd Msg )
savePhoto id model =
    case Dict.get id model.saves of
        Just (Saving _) ->
            ( { model | saves = Dict.insert id (Saving True) model.saves }, Cmd.none )

        _ ->
            ( { model | saves = Dict.insert id (Saving False) model.saves }
            , Api.updatePhoto id (photoInput id model) (PhotoSaved id)
            )


{-| What saving the photo sends: her words over the stored ones, made from
the version her change started from.
-}
photoInput : Int -> Model -> { alt : String, caption : String, photographerId : Maybe Int, version : Int }
photoInput id model =
    { alt = String.trim (altOf id model)
    , caption = String.trim (captionOf id model)
    , photographerId = creditOf id model
    , version =
        case Dict.get id model.bases of
            Just v ->
                v

            Nothing ->
                Photos.get id model.photos |> Maybe.map .version |> Maybe.withDefault 0
    }


{-| A change to the photo begins: unless one is already waiting, it is made
from the photo as she sees it.
-}
started : Int -> Model -> Model
started id model =
    case ( Dict.get id model.bases, Photos.get id model.photos ) of
        ( Nothing, Just p ) ->
            { model | bases = Dict.insert id p.version model.bases }

        _ ->
            model


{-| A photo whose card is gone: what she changed on it has nowhere to be
saved or undone, so it must not keep the page unsaved.
-}
forget : Int -> Model -> Model
forget id model =
    { model
        | alts = Dict.remove id model.alts
        , captions = Dict.remove id model.captions
        , credits = Dict.remove id model.credits
        , bases = Dict.remove id model.bases
        , saves = Dict.remove id model.saves
    }


{-| The page without a photo that is gone from the server.
-}
drop : Int -> Model -> Model
drop id model =
    let
        m =
            forget id model
    in
    { m
        | order = List.filter ((/=) id) model.order
        , savedOrder = List.filter ((/=) id) model.savedOrder
        , photos = Photos.remove id model.photos
    }


pending : Int -> Model -> Bool
pending id model =
    Dict.member id model.alts || Dict.member id model.captions || Dict.member id model.credits


focus : String -> Cmd Msg
focus =
    Ui.focus Ignored


subscriptions : Model -> Sub Msg
subscriptions model =
    Sub.map PhotosMsg (Photos.subscriptions model.photos)



-- VIEW


view : Model -> Html Msg
view model =
    let
        photos =
            List.filterMap (\id -> Photos.get id model.photos) model.order

        summary =
            Photos.busySummary photos model.photos
    in
    div [ class "flex flex-col gap-8" ]
        [ div [ class "flex flex-wrap gap-4 items-center justify-between" ]
            [ Ui.h1 "Galleri"
            , -- An upload before the gallery is read would be dropped from
              -- the order when the read answers.
              Ui.primaryButton [ A.id "legg-til-bilder", A.disabled (model.loading /= Ready) ] (PhotosMsg (Photos.pick Photos.Gallery True)) "+ Legg til bilder"
            ]
        , Ui.help [] "Bildene vises på galleri-siden i denne rekkefølgen. Alt du endrer her, lagres med en gang."
        , Ui.liveRegion model.announce
        , Photos.liveRegion model.photos
        , if summary == "" then
            text ""

          else
            div [ class "rounded-lg border-2 border-mose bg-lys-eukalyptus/20 p-4 font-bold", A.id "galleri-status" ] [ text summary ]
        , case model.orderFailed of
            Just e ->
                Ui.notice "error"
                    [ p [ attribute "role" "alert" ] [ text ("Rekkefølgen ble ikke lagret. " ++ Text.error e) ]
                    , div [] [ Ui.primaryButton [] RetryOrder "Prøv igjen" ]
                    ]

            Nothing ->
                text ""
        , div [ class "flex flex-col gap-2" ] (List.map (Photos.uploadRow PhotosMsg) (Photos.uploadsFor Photos.Gallery model.photos))
        , case model.loading of
            Loading ->
                Ui.spinnerText "Henter bildene …"

            LoadFailed e ->
                Ui.notice "error"
                    [ p [ attribute "role" "alert" ] [ text ("Klarte ikke å hente galleriet. " ++ Text.error e) ]
                    , div [] [ Ui.primaryButton [] RetryLoad "Prøv igjen" ]
                    ]

            Ready ->
                if List.isEmpty photos then
                    p [ class "text-sort/70 italic" ] [ text "Galleriet er tomt. Trykk «Legg til bilder» for å legge inn bilder." ]

                else
                    ul [ class "grid gap-5 sm:grid-cols-2 xl:grid-cols-3" ] (List.indexedMap (photoCard model (List.length photos)) photos)
        , deleteDialog model
        , Photos.dialog PhotosMsg model.photos
        ]


photoCard : Model -> Int -> Int -> Photo -> Html Msg
photoCard model n i photo =
    let
        altId =
            "alt-" ++ String.fromInt photo.id

        alt =
            altOf photo.id model
    in
    li [ class "bg-white border border-brown rounded-xl p-4 flex flex-col gap-3", attribute "data-photo" (String.fromInt photo.id) ]
        [ Photos.image [ class "w-full aspect-[4/3] rounded-lg" ] photo
        , p [ class "font-bold" ] [ text ("Bilde " ++ String.fromInt (i + 1) ++ " av " ++ String.fromInt n) ]
        , Photos.statusView PhotosMsg photo
        , Photos.sizeNote photo
        , Ui.field
            { id = altId
            , label = "Beskriv bildet"
            , help = "Lagres når du går videre fra feltet."
            , errors = []
            , control = Ui.input [ A.value alt, onInput (SetAlt photo.id), on "change" (D.map (\_ -> SavePhoto photo.id) targetValue) ]
            }
        , if String.trim alt == "" then
            p [ class "flex gap-2 items-center" ]
                [ span [ attribute "aria-hidden" "true", class "font-bold" ] [ text "!" ], text "Mangler beskrivelse. Den leses opp for blinde og hjelper Google." ]

          else
            text ""
        , Ui.field
            { id = "bildetekst-" ++ String.fromInt photo.id
            , label = Text.captionLabel
            , help = Text.captionHelp
            , errors = []
            , control = Ui.input [ A.value (captionOf photo.id model), onInput (SetCaption photo.id), on "change" (D.map (\_ -> SavePhoto photo.id) targetValue) ]
            }
        , case Dict.get photo.id model.saves of
            Just (Saving _) ->
                Ui.spinnerText "Lagrer …"

            Just Saved ->
                p [ class "text-mork-eukalyptus font-bold" ] [ span [ attribute "aria-hidden" "true" ] [ text "✓ " ], text "Lagret" ]

            Just (SaveFailed (Api.Conflict _ _)) ->
                div [ class "flex flex-col gap-2" ]
                    [ Ui.errorText ("lagre-feil-" ++ String.fromInt photo.id) [ Text.photoChanged ]
                    , div [ class "flex flex-wrap gap-2" ]
                        [ Ui.secondaryButton [] (TakeStored photo.id) "Bruk deres"
                        , Ui.secondaryButton [] (KeepMine photo.id) "Bruk min"
                        ]
                    ]

            Just (SaveFailed e) ->
                div [ class "flex flex-col gap-2" ]
                    [ Ui.errorText ("lagre-feil-" ++ String.fromInt photo.id) [ "Ikke lagret. " ++ Text.error e ]
                    , div [] [ Ui.secondaryButton [] (SavePhoto photo.id) "Prøv igjen" ]
                    ]

            Nothing ->
                text ""
        , Photos.photographerField
            { photoId = photo.id
            , selected = creditOf photo.id model
            , onSelect = SetPhotographer photo.id
            , toMsg = PhotosMsg
            }
            model.photos
        , div [ class "flex flex-wrap gap-2 mt-auto pt-2" ]
            [ Ui.secondaryButton [ A.id (Ui.moveId i -1), A.disabled (i == 0), attribute "aria-label" ("Flytt bilde " ++ String.fromInt (i + 1) ++ " tidligere") ] (Move i -1) "← Tidligere"
            , Ui.secondaryButton [ A.id (Ui.moveId i 1), A.disabled (i == n - 1), attribute "aria-label" ("Flytt bilde " ++ String.fromInt (i + 1) ++ " senere") ] (Move i 1) "Senere →"
            , Ui.dangerButton [ A.id ("slett-" ++ String.fromInt photo.id), attribute "aria-label" ("Slett bilde " ++ String.fromInt (i + 1)) ] (AskDelete photo.id) "Slett"
            ]
        ]


deleteDialog : Model -> Html Msg
deleteDialog model =
    case model.delete of
        Nothing ->
            text ""

        Just d ->
            Ui.modal { id = "slett-bilde", title = "Slette bildet?", onClose = CloseDelete, wide = False } <|
                case d.state of
                    InUse used ->
                        [ p [ class "text-lg" ]
                            [ text
                                ("Dette bildet brukes også i "
                                    ++ String.join " og " (List.map (\u -> "«" ++ u.title ++ "»") used)
                                    ++ ", så det kan ikke slettes helt."
                                )
                            ]
                        , p [ class "text-lg" ] [ text "Du kan ta det ut av galleriet i stedet. Da blir det liggende i arrangementet." ]
                        , div [ class "flex flex-col sm:flex-row gap-3 justify-end" ]
                            [ Ui.secondaryButton [] CloseDelete "Avbryt"
                            , Ui.primaryButton [ A.autofocus True ] (RemoveFromGallery d.id) "Ta ut av galleriet"
                            ]
                        ]

                    _ ->
                        [ p [ class "text-lg" ] [ text "Bildet blir borte fra galleriet for godt. Det kan ikke angres." ]
                        , case d.state of
                            DeleteFailed e ->
                                Ui.notice "error" [ p [ attribute "role" "alert" ] [ text (Text.error e) ] ]

                            _ ->
                                text ""
                        , div [ class "flex flex-col sm:flex-row gap-3 justify-end" ]
                            [ Ui.secondaryButton [ A.autofocus True, A.disabled (d.state == Deleting) ] CloseDelete "Nei, behold det"
                            , Ui.dangerButton [ A.disabled (d.state == Deleting) ]
                                ConfirmDelete
                                (if d.state == Deleting then
                                    "Sletter …"

                                 else
                                    "Ja, slett"
                                )
                            ]
                        ]
